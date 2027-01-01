package authz

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	corev3 "github.com/envoyproxy/go-control-plane/envoy/config/core/v3"
	authv3 "github.com/envoyproxy/go-control-plane/envoy/service/auth/v3"
	typev3 "github.com/envoyproxy/go-control-plane/envoy/type/v3"
	"google.golang.org/genproto/googleapis/rpc/status"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/health"

	"github.com/cheleb/angband-synth/api/v1alpha1"
	"github.com/cheleb/angband-synth/internal/egress"
	"github.com/cheleb/angband-synth/internal/store"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	authnv1 "k8s.io/api/authentication/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/dynamic/dynamicinformer"
	"k8s.io/client-go/informers"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/cache"
)

type server struct {
	authv3.UnimplementedAuthorizationServer
	policy     atomic.Pointer[Policy]
	grants     *GrantStore
	identity   *Identity
	namespaces *Namespaces // the agents' namespaces: a pod elsewhere is never an agent
	log        *slog.Logger
}

// headersOf returns the request headers with lowercase names. Envoy sends either the plain map or,
// when raw header encoding is on, a HeaderMap.
func headersOf(h *authv3.AttributeContext_HttpRequest) map[string]string {
	out := map[string]string{}
	for k, v := range h.GetHeaders() {
		out[strings.ToLower(k)] = v
	}
	for _, hv := range h.GetHeaderMap().GetHeaders() {
		v := hv.GetValue()
		if v == "" {
			v = string(hv.GetRawValue())
		}
		out[strings.ToLower(hv.GetKey())] = v
	}
	return out
}

func (s *server) Check(ctx context.Context, req *authv3.CheckRequest) (*authv3.CheckResponse, error) {
	httpReq := req.GetAttributes().GetRequest().GetHttp()
	headers := headersOf(httpReq)
	host := StripPort(httpReq.GetHost())
	if host == "" {
		host = StripPort(headers[":authority"])
	}
	source := req.GetAttributes().GetSource().GetAddress().GetSocketAddress().GetAddress()

	podInfo, known := s.identity.Await(ctx, source)
	agent := ""
	var grant *AgentGrant
	// A pod's grant is in the pod's own namespace, and only an agents' namespace has agents (decision 4 of 7g).
	if known && podInfo.Agent != "" && s.namespaces.Has(podInfo.Namespace) {
		agent = podInfo.Agent
		grant = s.grants.Get(podInfo.Namespace, agent)
	}
	d := Authorize(s.policy.Load(), grant, time.Now(), agent, host, headers)
	recordDecision(ctx, d)

	attrs := []any{"source", source, "namespace", podInfo.Namespace, "pod", podInfo.Name, "agent", agent, "host", host, "method", httpReq.GetMethod(), "path", logPath(httpReq.GetPath())}
	if !d.Allow {
		s.log.Warn("deny", append(attrs, "leak", d.Leak, "reason", d.Reason, "detail", d.Detail)...)
		return &authv3.CheckResponse{
			Status: &status.Status{Code: int32(codes.PermissionDenied)},
			HttpResponse: &authv3.CheckResponse_DeniedResponse{DeniedResponse: &authv3.DeniedHttpResponse{
				Status: &typev3.HttpStatus{Code: typev3.StatusCode_Forbidden},
				Body:   "angband-authz: " + d.Reason + "\n",
			}},
		}, nil
	}

	if d.Answer != "" {
		// Envoy sends a "denied" response's status and body as they are: a 200 here is the answer, and nothing is forwarded.
		s.log.Info("answer", append(attrs, "secrets", d.Used)...)
		return &authv3.CheckResponse{
			Status: &status.Status{Code: int32(codes.PermissionDenied)},
			HttpResponse: &authv3.CheckResponse_DeniedResponse{DeniedResponse: &authv3.DeniedHttpResponse{
				Status:  &typev3.HttpStatus{Code: typev3.StatusCode_OK},
				Headers: []*corev3.HeaderValueOption{{Header: &corev3.HeaderValue{Key: "content-type", Value: "application/json; charset=utf-8"}, AppendAction: corev3.HeaderValueOption_OVERWRITE_IF_EXISTS_OR_ADD}},
				Body:    d.Answer,
			}},
		}, nil
	}

	s.log.Info("allow", append(attrs, "secrets", d.Used)...)
	var set []*corev3.HeaderValueOption
	for k, v := range d.Set {
		set = append(set, &corev3.HeaderValueOption{
			Header:       &corev3.HeaderValue{Key: k, Value: v},
			AppendAction: corev3.HeaderValueOption_OVERWRITE_IF_EXISTS_OR_ADD,
		})
	}
	return &authv3.CheckResponse{
		Status:       &status.Status{Code: int32(codes.OK)},
		HttpResponse: &authv3.CheckResponse_OkResponse{OkResponse: &authv3.OkHttpResponse{Headers: set}},
	}, nil
}

// Config is angband-authz's configuration. cmd/angband-authz fills it from the environment.
type Config struct {
	SecretsDir string // mounted real values, one file per key
	// PersonalNamespace holds the personal secrets, a Secret per user and key, watched ("": none).
	PersonalNamespace string
	ValuesPoll        time.Duration // how often SecretsDir is checked for new values (0 = 10 s)
	// AgentNamespaceSelector selects the agents' namespaces (a label selector; "" = DefaultAgentNamespaceSelector):
	// pods and AgentGrants are watched in every namespace, and trusted only in those.
	AgentNamespaceSelector string
	GrantsNamespace        string        // the catalog ConfigMap, and our own ServiceAccount
	GrantsConfigMap        string        // the catalog's name
	SelfServiceAccount     string        // our ServiceAccount, for federation tokens (TokenRequest API)
	MaxTokenCache          time.Duration // cap on how long minted tokens are cached (0 = no cap)
	TokenEgress            string        // host:port token traffic is dialled through ("" = direct)
	ExtraRootsFile         string        // PEM CAs trusted for token endpoints besides the system's (the e2e tests' fakes)
	ExtraTokenHosts        []string      // token-endpoint hosts allowed beyond the defaults
	ListenAddr             string        // gRPC (ext_authz + health)
	Drain                  time.Duration // after SIGTERM: not ready, still serving, for this long (0 = DefaultDrain)
	PodName                string        // this replica, for leader election ("" = the host name)
	StatusLease            string        // the Lease electing the AgentGrant status writer ("" = angband-authz-status)
	OTLPEndpoint           string        // metrics (and logs, if OTLPLogs) pushed here over OTLP/gRPC ("" = not exported)
	OTLPLogs               bool          // also export logs over OTLP (stdout keeps them all the same)
	LogHandler             *LogHandler   // the handler behind Log, if log export may be switched on
	StoreAddr              string        // the secret store (OpenBao), for Transit signing ("" = none)
	StoreCAFile            string        // the store CA (PEM), to verify StoreAddr
	StoreRole              string        // the store's Kubernetes auth role for angband-authz
	StoreAudience          string        // the audience of the ServiceAccount token sent to the store ("" = openbao)
	TransitMount           string        // the Transit engine's mount ("" = transit)
	MetricsInterval        time.Duration // push period (0 = 15 s)
	Log                    *slog.Logger
}

// Run serves ext_authz until ctx is cancelled. It returns an error if setup fails or the caches don't sync.
func Run(ctx context.Context, c Config) error {
	log := c.Log
	secretsDir, grantsNS, grantsCM := c.SecretsDir, c.GrantsNamespace, c.GrantsConfigMap
	agentNSSelector := c.AgentNamespaceSelector
	if agentNSSelector == "" {
		agentNSSelector = DefaultAgentNamespaceSelector
	}

	cfg, err := rest.InClusterConfig()
	if err != nil {
		return fmt.Errorf("in-cluster config: %w", err)
	}
	client, err := kubernetes.NewForConfig(cfg)
	if err != nil {
		return fmt.Errorf("kubernetes client: %w", err)
	}

	// ctx ends at SIGTERM; run ends after the drain, when the server has stopped. The informers and the value
	// watcher follow run, so a draining replica still decides with fresh grants, pods and values.
	run, stopRun := context.WithCancel(context.WithoutCancel(ctx))
	defer stopRun()

	// Metrics: pushed over OTLP until the server has stopped (flushed then, so the last counts arrive).
	// The exporters' own errors go to stdout only: exporting them would loop.
	telLog := log
	if c.LogHandler != nil {
		telLog = c.LogHandler.Stdout()
	}
	meter, stopMetrics, err := SetupTelemetry(ctx, TelemetryConfig{Endpoint: c.OTLPEndpoint, Interval: c.MetricsInterval, Replica: c.PodName, Log: telLog})
	if err != nil {
		return err
	}
	// Logs over OTLP too, until the end (flushed then); stdout keeps every record regardless.
	if c.OTLPLogs && c.OTLPEndpoint != "" {
		stopLogs, err := SetupLogExport(ctx, LogExportConfig{Endpoint: c.OTLPEndpoint, Replica: c.PodName, Handler: c.LogHandler})
		if err != nil {
			return err
		}
		defer func() {
			fctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer cancel()
			if err := stopLogs(fctx); err != nil {
				telLog.Warn("logs: final flush failed", "err", err)
			}
		}()
	}
	defer func() {
		fctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if err := stopMetrics(fctx); err != nil {
			log.Warn("metrics: final flush failed", "err", err)
		}
	}()

	srv := &server{identity: NewIdentity(log), grants: NewGrantStore(), namespaces: NewNamespaces(), log: log}
	srv.grants.UserOf = srv.namespaces.User
	federated := NewFederated()
	srv.grants.FederatedOf = federated.Of
	var serving atomic.Bool // the heartbeat: synced, and not stopping
	if err := registerGauges(meter, func() GrantCounts { return countGrants(srv.policy.Load(), srv.grants.All(), time.Now()) }, serving.Load); err != nil {
		return fmt.Errorf("metrics: %w", err)
	}
	go func() { <-ctx.Done(); serving.Store(false) }()
	resyncStatus := func() {} // set once the AgentGrant informer exists
	// Only the elected replica writes AgentGrant status; every replica decides.
	var leading atomic.Bool
	readValue := func(name string) (string, error) {
		b, err := os.ReadFile(filepath.Join(secretsDir, filepath.Base(name)))
		return string(b), err
	}

	// Workload identity federation: a fresh token for our own ServiceAccount per exchange (TokenRequest API),
	// one source per (secret, settings), kept across grants reloads so cached access tokens survive.
	selfNS, selfSA := grantsNS, c.SelfServiceAccount
	maxCache := c.MaxTokenCache
	mint := func(ctx context.Context, audience string) (string, error) {
		exp := int64(600)
		tr, err := client.CoreV1().ServiceAccounts(selfNS).CreateToken(ctx, selfSA, &authnv1.TokenRequest{
			Spec: authnv1.TokenRequestSpec{Audiences: []string{audience}, ExpirationSeconds: &exp},
		}, metav1.CreateOptions{})
		if err != nil {
			return "", err
		}
		return tr.Status.Token, nil
	}
	// Phase 8b: token traffic leaves through the gateway's pass-through listener (authz has no internet access).
	tokenEgress := c.TokenEgress
	base, err := egress.Transport(c.ExtraRootsFile)
	if err != nil {
		return err
	}
	if c.ExtraRootsFile != "" {
		log.Warn("token endpoints: extra trusted roots (a test setting)", "file", c.ExtraRootsFile)
	}
	tokenClient := egress.Client(tokenEgress, base, 15*time.Second)
	log.Info("token egress", "via", map[bool]string{true: tokenEgress, false: "direct"}[tokenEgress != ""])
	var wifMu sync.Mutex
	wifSources := map[string]*WIFSource{}
	newWIF := func(name string, cfg WIFConfig) CredentialSource {
		wifMu.Lock()
		defer wifMu.Unlock()
		k := name + "|" + cfg.key()
		if s, ok := wifSources[k]; ok {
			return s
		}
		s := NewWIFSource(name, cfg, mint, tokenClient, log, maxCache)
		wifSources[k] = s
		return s
	}
	// Google: one source per (secret, project), as above.
	googleSources := map[string]*GoogleSource{}
	newGoogle := func(name string, cfg GoogleConfig) CredentialSource {
		wifMu.Lock()
		defer wifMu.Unlock()
		k := name + "|" + cfg.audience()
		if s, ok := googleSources[k]; ok {
			return s
		}
		s := NewGoogleSource(name, cfg, mint, tokenClient, log, maxCache, "")
		googleSources[k] = s
		return s
	}
	// GitHub App: one source per (secret, settings incl. scope, key), so a rotated key or a new scope gets its own
	// cache, and agents with the same scope share a token. The family is the secret; Scoped() picks the per-scope source.
	appSources := map[string]*GitHubAppSource{}
	getApp := func(name string, cfg GitHubAppConfig, signer AppSigner) CredentialSource {
		wifMu.Lock()
		defer wifMu.Unlock()
		k := name + "|" + cfg.key() + "|" + signer.ID()
		if s, ok := appSources[k]; ok {
			return s
		}
		s := NewGitHubAppSource(name, cfg, signer, tokenClient, log, maxCache)
		appSources[k] = s
		return s
	}
	newGitHubApp := func(name string, cfg GitHubAppConfig, signer AppSigner) CredentialSource {
		return &GitHubAppFamily{Name: name, Cfg: cfg, Signer: signer, Get: getApp}
	}
	// The personal secrets' values: an informer's, below (none without their namespace).
	personal := NewPersonalValues()
	sources := Sources{WIF: newWIF, Google: newGoogle, GitHubApp: newGitHubApp, ExtraTokenHosts: c.ExtraTokenHosts,
		UserValues: personal.Values}
	// The secret store's Transit engine: the GitHub App's key stays in the store, which signs the App's JWTs.
	if c.StoreAddr != "" {
		sc, err := newStoreClient(c, mint)
		if err != nil {
			return err
		}
		sources.Transit = func(key string) AppSigner { return &TransitSigner{Client: sc, Key: key} }
		log.Info("secret store: Transit signing", "addr", c.StoreAddr, "role", c.StoreRole, "mount", sc.Mount)
	}

	// The agents' namespaces (labelled): a new user's is picked up as it appears; one that loses the label stops
	// being trusted. Grants' status is written only there.
	nsFactory := informers.NewSharedInformerFactoryWithOptions(client, 0,
		informers.WithTweakListOptions(func(o *metav1.ListOptions) { o.LabelSelector = agentNSSelector }))
	nsInf := nsFactory.Core().V1().Namespaces().Informer()
	nsInf.AddEventHandler(cache.ResourceEventHandlerFuncs{
		AddFunc: func(o any) {
			n := o.(*corev1.Namespace)
			srv.namespaces.Upsert(n)
			log.Info("agents' namespace", "namespace", n.Name)
			resyncStatus()
		},
		UpdateFunc: func(_, o any) {
			n := o.(*corev1.Namespace)
			before := srv.namespaces.User(n.Name)
			srv.namespaces.Upsert(n)
			if srv.namespaces.User(n.Name) != before {
				log.Info("agents' namespace changed user", "namespace", n.Name, "user", srv.namespaces.User(n.Name))
				resyncStatus() // its grants' personal secrets are someone else's now
			}
		},
		DeleteFunc: func(o any) {
			if t, ok := o.(cache.DeletedFinalStateUnknown); ok {
				o = t.Obj
			}
			if n, ok := o.(*corev1.Namespace); ok {
				srv.namespaces.Delete(n.Name)
				log.Info("agents' namespace removed", "namespace", n.Name)
			}
		},
	})

	// Agents' pods (labelled with their agent), in every namespace → identity.
	podFactory := informers.NewSharedInformerFactoryWithOptions(client, 0,
		informers.WithTweakListOptions(func(o *metav1.ListOptions) { o.LabelSelector = AgentLabel }))
	podInf := podFactory.Core().V1().Pods().Informer()
	podInf.AddEventHandler(cache.ResourceEventHandlerFuncs{
		AddFunc:    func(o any) { srv.identity.Upsert(o.(*corev1.Pod)) },
		UpdateFunc: func(_, o any) { srv.identity.Upsert(o.(*corev1.Pod)) },
		DeleteFunc: func(o any) {
			if t, ok := o.(cache.DeletedFinalStateUnknown); ok {
				o = t.Obj
			}
			if p, ok := o.(*corev1.Pod); ok {
				srv.identity.Delete(p)
			}
		},
	})

	// AgentGrants in every namespace → grant store, and (in the agents' namespaces) their Accepted status.
	dyn, err := dynamic.NewForConfig(cfg)
	if err != nil {
		return fmt.Errorf("dynamic client: %w", err)
	}
	status := &StatusWriter{Dyn: dyn, Log: log, Policy: srv.policy.Load, Now: time.Now, UserOf: srv.namespaces.User,
		FederatedOf: federated.Of}
	grantFactory := dynamicinformer.NewFilteredDynamicSharedInformerFactory(dyn, 0, metav1.NamespaceAll, nil)
	grantInf := grantFactory.ForResource(AgentGrantGVR).Informer()
	upsertGrant := func(o any) {
		u, ok := o.(*unstructured.Unstructured)
		if !ok {
			return
		}
		if g, err := grantFromUnstructured(u); err != nil {
			log.Error("agentgrant unreadable: its agent is denied", "grant", u.GetNamespace()+"/"+u.GetName(), "err", err)
			srv.grants.Delete(u.GetNamespace(), u.GetName())
		} else {
			prev := srv.grants.Get(g.Namespace, g.Name)
			srv.grants.Upsert(g)
			if prev == nil || prev.Generation != g.Generation {
				log.Info("agentgrant loaded", "grant", g.Namespace+"/"+g.Name, "generation", g.Generation, "secrets", g.Spec.Secrets, "hosts", g.Spec.Hosts)
			}
		}
		if leading.Load() && srv.namespaces.Has(u.GetNamespace()) {
			status.Sync(u)
		}
	}
	grantInf.AddEventHandler(cache.ResourceEventHandlerFuncs{
		AddFunc:    upsertGrant,
		UpdateFunc: func(_, o any) { upsertGrant(o) },
		DeleteFunc: func(o any) {
			if t, ok := o.(cache.DeletedFinalStateUnknown); ok {
				o = t.Obj
			}
			if u, ok := o.(*unstructured.Unstructured); ok {
				srv.grants.Delete(u.GetNamespace(), u.GetName())
				log.Info("agentgrant removed", "grant", u.GetNamespace()+"/"+u.GetName())
			}
		},
	})
	resyncStatus = func() {
		if !leading.Load() || !grantInf.HasSynced() {
			return
		}
		for _, o := range grantInf.GetStore().List() {
			if u, ok := o.(*unstructured.Unstructured); ok && srv.namespaces.Has(u.GetNamespace()) {
				status.Sync(u)
			}
		}
	}

	// The Users → their grants of the organization's access (step 15b): one given or taken back is a new look at
	// the grants' status.
	userInf := grantFactory.ForResource(v1alpha1.UserResource).Informer()
	userInf.AddEventHandler(cache.ResourceEventHandlerFuncs{
		AddFunc: func(o any) {
			if u, ok := o.(*unstructured.Unstructured); ok && federated.Upsert(u) {
				resyncStatus()
			}
		},
		UpdateFunc: func(_, o any) {
			if u, ok := o.(*unstructured.Unstructured); ok && federated.Upsert(u) {
				log.Info("user's organization access changed", "user", u.GetName())
				resyncStatus()
			}
		},
		DeleteFunc: func(o any) {
			if t, ok := o.(cache.DeletedFinalStateUnknown); ok {
				o = t.Obj
			}
			if u, ok := o.(*unstructured.Unstructured); ok && federated.Delete(u.GetName()) {
				resyncStatus()
			}
		},
	})

	// Other organizations' installations (plans/several-organizations.md, step 14a): every replica reads their status
	// and decides with the accepted ones; the elected replica checks each against GitHub and writes it. An accepted one
	// that comes or goes is a new look at the grants (UnknownInstallation).
	installs := NewInstallationStore()
	orgs := NewAnthropicOrgStore()
	projects := NewGoogleProjectStore()
	// The catalog alone; srv.policy is it with the accepted installations, Anthropic organizations and Google Cloud projects.
	var catalog atomic.Pointer[Policy]
	compose := func() {
		srv.policy.Store(catalog.Load().WithInstallations(installs.Accepted()).WithAnthropic(orgs.Accepted()).WithGoogle(projects.Accepted()))
	}
	checker := &InstallationChecker{Dyn: dyn, Log: log, Policy: catalog.Load, Signer: sources.Transit, Client: tokenClient, Now: time.Now}
	checks := newPending() // installations to check, by name (the elected replica's)
	checkAll := func() {
		for _, n := range installs.Names() {
			checks.add(n)
		}
	}
	instInf := grantFactory.ForResource(v1alpha1.GitHubInstallationResource).Informer()
	upsertInstall := func(o any) {
		u, ok := o.(*unstructured.Unstructured)
		if !ok {
			return
		}
		if installs.Upsert(u) {
			log.Info("organization installations changed", "accepted", slices.Sorted(maps.Keys(installs.Accepted())))
			compose()
			resyncStatus()
		}
		checks.add(u.GetName())
	}
	instInf.AddEventHandler(cache.ResourceEventHandlerFuncs{
		AddFunc:    upsertInstall,
		UpdateFunc: func(_, o any) { upsertInstall(o) },
		DeleteFunc: func(o any) {
			if t, ok := o.(cache.DeletedFinalStateUnknown); ok {
				o = t.Obj
			}
			if u, ok := o.(*unstructured.Unstructured); ok && installs.Delete(u.GetName()) {
				log.Info("organization installation removed", "installation", u.GetName())
				compose()
				resyncStatus()
			}
		},
	})

	// Anthropic organizations (plans/anthropic-organizations.md): the elected replica checks each with one token
	// exchange and writes it (16a); every replica reads their status, and a grant's federated tokens are its
	// repository's organization's linked one (16b). An accepted one that comes, goes or changes is a new look at the
	// grants (NoAnthropicOrganization).
	orgChecker := &AnthropicOrgChecker{Dyn: dyn, Log: log, Policy: catalog.Load, Mint: mint, Client: tokenClient, Now: time.Now}
	orgChecks := newPending()
	orgInf := grantFactory.ForResource(v1alpha1.AnthropicOrganizationResource).Informer()
	checkOrgs := func() {
		for _, n := range orgInf.GetStore().ListKeys() {
			orgChecks.add(n)
		}
	}
	addOrg := func(o any) {
		u, ok := o.(*unstructured.Unstructured)
		if !ok {
			return
		}
		if orgs.Upsert(u) {
			log.Info("anthropic organizations changed", "accepted", slices.Sorted(maps.Keys(orgs.Accepted())))
			compose()
			resyncStatus()
		}
		orgChecks.add(u.GetName())
	}
	orgInf.AddEventHandler(cache.ResourceEventHandlerFuncs{
		AddFunc:    addOrg,
		UpdateFunc: func(_, o any) { addOrg(o) },
		DeleteFunc: func(o any) {
			if t, ok := o.(cache.DeletedFinalStateUnknown); ok {
				o = t.Obj
			}
			if u, ok := o.(*unstructured.Unstructured); ok && orgs.Delete(u.GetName()) {
				log.Info("anthropic organization removed", "organization", u.GetName())
				compose()
				resyncStatus()
			}
		},
	})

	// Google Cloud projects (plans/antigravity-harness.md, step 18d): as the Anthropic organizations. An accepted one that comes,
	// goes or changes is a new look at the grants (NoGoogleCloudProject).
	projectChecker := &GoogleProjectChecker{Dyn: dyn, Log: log, Mint: mint, Client: tokenClient, Now: time.Now}
	projectChecks := newPending()
	projectInf := grantFactory.ForResource(v1alpha1.GoogleCloudProjectResource).Informer()
	checkProjects := func() {
		for _, n := range projectInf.GetStore().ListKeys() {
			projectChecks.add(n)
		}
	}
	addProject := func(o any) {
		u, ok := o.(*unstructured.Unstructured)
		if !ok {
			return
		}
		if projects.Upsert(u) {
			log.Info("google cloud projects changed", "accepted", slices.Sorted(maps.Keys(projects.Accepted())))
			compose()
			resyncStatus()
		}
		projectChecks.add(u.GetName())
	}
	projectInf.AddEventHandler(cache.ResourceEventHandlerFuncs{
		AddFunc:    addProject,
		UpdateFunc: func(_, o any) { addProject(o) },
		DeleteFunc: func(o any) {
			if t, ok := o.(cache.DeletedFinalStateUnknown); ok {
				o = t.Obj
			}
			if u, ok := o.(*unstructured.Unstructured); ok && projects.Delete(u.GetName()) {
				log.Info("google cloud project removed", "project", u.GetName())
				compose()
				resyncStatus()
			}
		},
	})

	// The grants ConfigMap → the secret catalog (swapped in one step; a bad file keeps the previous one).
	// One load at a time: the ConfigMap's events, the files' and the personal Secrets' each cause one, and the last to
	// finish must have read the newest values.
	var lastCM atomic.Pointer[corev1.ConfigMap]
	var loading sync.Mutex
	load := func(o any) {
		loading.Lock()
		defer loading.Unlock()
		cm := o.(*corev1.ConfigMap)
		lastCM.Store(cm)
		p, err := ParseGrants([]byte(cm.Data["grants.yaml"]), readValue, sources)
		recordCatalogLoad(err)
		if err != nil {
			log.Error("grants rejected, keeping previous policy", "err", err, "resourceVersion", cm.ResourceVersion)
			return
		}
		for _, sec := range p.Secrets {
			switch {
			case sec.LinkedOnly:
				log.Info(sec.Kind+" secret: linked organizations only", "secret", sec.Name)
			case sec.Template:
				log.Info("github-app secret: organizations' installations only", "secret", sec.Name)
			}
			if sec.Unavailable != "" && !sec.LinkedOnly {
				log.Warn("secret unavailable", "secret", sec.Name, "err", sec.Unavailable)
			}
			if sec.Personal {
				log.Info("personal secret", "secret", sec.Name, "users", len(sec.PerUser))
			}
		}
		catalog.Store(p)
		compose()
		initSeries(p)
		log.Info("secret catalog loaded", "secrets", len(p.Secrets), "resourceVersion", cm.ResourceVersion)
		resyncStatus() // acceptance depends on the catalog (known secrets, ceilings)
		checkAll()     // and the installations' (its owners, its API)
		checkOrgs()    // and the Anthropic organizations' (its token endpoint)
	}
	cmFactory := informers.NewSharedInformerFactoryWithOptions(client, 0, informers.WithNamespace(grantsNS),
		informers.WithTweakListOptions(func(o *metav1.ListOptions) { o.FieldSelector = "metadata.name=" + grantsCM }))
	cmInf := cmFactory.Core().V1().ConfigMaps().Informer()
	cmInf.AddEventHandler(cache.ResourceEventHandlerFuncs{
		AddFunc:    load,
		UpdateFunc: func(_, o any) { load(o) },
		DeleteFunc: func(any) {
			catalog.Store(nil)
			compose()
			log.Warn("secret catalog deleted: denying everything")
			resyncStatus()
		},
	})

	// The personal secrets, in their own namespace (phase 8, step 5b): a user's new value is picked up as it appears.
	synced := []cache.InformerSynced{nsInf.HasSynced, podInf.HasSynced, cmInf.HasSynced, grantInf.HasSynced, userInf.HasSynced, instInf.HasSynced,
		orgInf.HasSynced, projectInf.HasSynced}
	changed := newPending()
	startPersonal := func(<-chan struct{}) {}
	if c.PersonalNamespace != "" {
		f := informers.NewSharedInformerFactoryWithOptions(client, 0, informers.WithNamespace(c.PersonalNamespace))
		inf := f.Core().V1().Secrets().Informer()
		reg, err := inf.AddEventHandler(cache.ResourceEventHandlerFuncs{
			AddFunc:    func(o any) { changed.add(personal.Upsert(o.(*corev1.Secret))) },
			UpdateFunc: func(_, o any) { changed.add(personal.Upsert(o.(*corev1.Secret))) },
			DeleteFunc: func(o any) {
				if t, ok := o.(cache.DeletedFinalStateUnknown); ok {
					o = t.Obj
				}
				if s, ok := o.(*corev1.Secret); ok {
					changed.add(personal.Delete(s.Name))
				}
			},
		})
		if err != nil {
			return fmt.Errorf("personal secrets: %w", err)
		}
		synced = append(synced, reg.HasSynced) // the handler has them all, not only the cache
		startPersonal = f.Start
	}

	lis, err := net.Listen("tcp", c.ListenAddr)
	if err != nil {
		return fmt.Errorf("listen: %w", err)
	}
	g := grpc.NewServer()
	authv3.RegisterAuthorizationServer(g, srv)
	hs := health.NewServer()
	hs.SetServingStatus("", healthpb.HealthCheckResponse_NOT_SERVING)
	healthpb.RegisterHealthServer(g, hs)

	// New real values (the Secret updated, the kubelet swapped the files) → the catalog parsed again with them.
	// Sources are reused by settings and key, so unchanged secrets keep their cached tokens.
	poll := c.ValuesPoll
	if poll <= 0 {
		poll = 10 * time.Second
	}
	go WatchValues(run, secretsDir, poll, log, func(changed []string) {
		log.Info("secret values changed", "keys", changed)
		recordValuesReload()
		if cm := lastCM.Load(); cm != nil {
			load(cm)
		}
	})

	reloadPersonal := func() {
		keys := changed.take()
		if len(keys) == 0 {
			return
		}
		log.Info("personal secret values changed", "keys", keys)
		recordValuesReload()
		if cm := lastCM.Load(); cm != nil {
			load(cm)
		}
	}
	stop := run.Done()
	startPersonal(stop)
	nsFactory.Start(stop)
	podFactory.Start(stop)
	cmFactory.Start(stop)
	grantFactory.Start(stop)
	var syncErr atomic.Pointer[error]
	sigterm := ctx
	go func() {
		ctx, cancel := context.WithTimeout(run, 60*time.Second)
		defer cancel()
		if !cache.WaitForCacheSync(ctx.Done(), synced...) {
			err := fmt.Errorf("cache sync (are the AgentGrant, User, GitHubInstallation, AnthropicOrganization and GoogleCloudProject CRDs installed? may it read the personal secrets' namespace?): %w", ctx.Err())
			syncErr.Store(&err)
			g.Stop()
			return
		}
		reloadPersonal() // the users' values are in the catalog before the first decision
		go func() {
			for {
				select {
				case <-run.Done():
					return
				case <-changed.wake:
					reloadPersonal()
				}
			}
		}()
		resyncStatus()
		// The installations' checks, one at a time (each asks GitHub), and all of them again every 10 minutes: one
		// suspended or reinstalled meanwhile shows. The Anthropic organizations' the same way (each asks Anthropic): a
		// federation rule removed meanwhile shows.
		// One GitHub or Anthropic couldn't be asked about (Unreachable: at a start, before the egress is up) is asked
		// again soon, not 10 minutes later: until then, its organization has no GitHub, or no Claude.
		go func() {
			every := time.NewTicker(10 * time.Minute)
			defer every.Stop()
			soon := time.NewTicker(retryUnreachable)
			defer soon.Stop()
			for {
				select {
				case <-run.Done():
					return
				case <-every.C:
					checkAll()
					checkOrgs()
					checkProjects()
				case <-soon.C:
					for _, n := range unreachable(instInf.GetStore().List(), InstallationUnreachable) {
						checks.add(n)
					}
					for _, n := range unreachable(orgInf.GetStore().List(), AnthropicOrgUnreachable) {
						orgChecks.add(n)
					}
					for _, n := range unreachable(projectInf.GetStore().List(), GoogleProjectUnreachable) {
						projectChecks.add(n)
					}
				case <-projectChecks.wake:
					for _, n := range projectChecks.take() {
						if !leading.Load() {
							continue
						}
						if o, ok, _ := projectInf.GetStore().GetByKey(n); ok {
							projectChecker.Sync(run, o.(*unstructured.Unstructured))
						}
					}
				case <-orgChecks.wake:
					for _, n := range orgChecks.take() {
						if !leading.Load() {
							continue
						}
						if o, ok, _ := orgInf.GetStore().GetByKey(n); ok {
							orgChecker.Sync(run, o.(*unstructured.Unstructured))
						}
					}
				case <-checks.wake:
					for _, n := range checks.take() {
						if !leading.Load() {
							continue
						}
						if o, ok, _ := instInf.GetStore().GetByKey(n); ok {
							checker.Sync(run, o.(*unstructured.Unstructured))
						}
					}
				}
			}
		}()
		checkAll()
		checkOrgs()
		checkProjects()
		hs.SetServingStatus("", healthpb.HealthCheckResponse_SERVING)
		serving.Store(sigterm.Err() == nil) // not if SIGTERM came first
		log.Info("caches synced, serving")
	}()

	// Status writer election. It ends with ctx (SIGTERM), releasing the Lease: the other replica takes over while
	// this one drains.
	id := c.PodName
	if id == "" {
		id, _ = os.Hostname()
	}
	lease := c.StatusLease
	if lease == "" {
		lease = StatusLeaseName
	}
	go RunLeaderElection(ctx, LeaderConfig{Client: client, Namespace: grantsNS, Name: lease, Identity: id, Log: log},
		func() { leading.Store(true); resyncStatus(); checkAll(); checkOrgs(); checkProjects() },
		func() { leading.Store(false) })

	drain := c.Drain
	if drain <= 0 {
		drain = DefaultDrain
	}
	go drainThenStop(ctx, drain, hs, g, log)

	log.Info("listening", "addr", c.ListenAddr, "agentNamespaces", agentNSSelector, "catalog", grantsNS+"/"+grantsCM)
	if err := g.Serve(lis); err != nil {
		return fmt.Errorf("serve: %w", err)
	}
	if e := syncErr.Load(); e != nil {
		return *e
	}
	return nil
}

// newStoreClient is the Transit client: direct to the store inside the cluster (not through the gateway), over TLS
// verified against the store CA, logging in with a fresh token of our own ServiceAccount.
func newStoreClient(c Config, mint func(ctx context.Context, audience string) (string, error)) (*store.Client, error) {
	pemData, err := os.ReadFile(c.StoreCAFile)
	if err != nil {
		return nil, fmt.Errorf("store CA: %w", err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(pemData) {
		return nil, fmt.Errorf("store CA %s: no certificate", c.StoreCAFile)
	}
	aud, mount := c.StoreAudience, c.TransitMount
	if aud == "" {
		aud = "openbao"
	}
	if mount == "" {
		mount = "transit"
	}
	if c.StoreRole == "" {
		return nil, fmt.Errorf("store: no role (ANGBAND_STORE_ROLE)")
	}
	return &store.Client{
		Addr: c.StoreAddr, Mount: mount, Role: c.StoreRole, Audience: aud, JWT: mint,
		HTTP: &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{
			TLSClientConfig: &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS13},
		}},
	}, nil
}

// logPath is the request path as logged: without its query string, which can carry a credential an agent was
// given or found (?access_token=…). The gateway's OTLP access log drops it the same way.
func logPath(p string) string {
	if i := strings.IndexByte(p, '?'); i >= 0 {
		return p[:i]
	}
	return p
}
