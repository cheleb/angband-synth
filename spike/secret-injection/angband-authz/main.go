package main

import (
	"context"
	"crypto/rsa"
	"log/slog"
	"net"
	"os"
	"path/filepath"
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
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	authnv1 "k8s.io/api/authentication/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/informers"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/cache"
)

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

type server struct {
	authv3.UnimplementedAuthorizationServer
	policy   atomic.Pointer[Policy]
	identity *Identity
	log      *slog.Logger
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

func (s *server) Check(_ context.Context, req *authv3.CheckRequest) (*authv3.CheckResponse, error) {
	httpReq := req.GetAttributes().GetRequest().GetHttp()
	headers := headersOf(httpReq)
	host := StripPort(httpReq.GetHost())
	if host == "" {
		host = StripPort(headers[":authority"])
	}
	source := req.GetAttributes().GetSource().GetAddress().GetSocketAddress().GetAddress()

	podInfo, known := s.identity.Lookup(source)
	run := ""
	if known {
		run = podInfo.Run
	}
	d := Authorize(s.policy.Load(), run, host, headers)

	attrs := []any{"source", source, "pod", podInfo.Name, "run", run, "host", host, "method", httpReq.GetMethod(), "path", httpReq.GetPath()}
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

func main() {
	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	fatal := func(msg string, err error) { log.Error(msg, "err", err); os.Exit(1) }

	secretsDir := env("ANGBAND_SECRETS_DIR", "/var/run/angband/secrets")
	agentNS := env("ANGBAND_AGENT_NAMESPACE", "angband-spike")
	grantsNS := env("ANGBAND_GRANTS_NAMESPACE", "angband-spike-egress")
	grantsCM := env("ANGBAND_GRANTS_CONFIGMAP", "angband-grants")

	cfg, err := rest.InClusterConfig()
	if err != nil {
		fatal("in-cluster config", err)
	}
	client, err := kubernetes.NewForConfig(cfg)
	if err != nil {
		fatal("kubernetes client", err)
	}

	srv := &server{identity: NewIdentity(log), log: log}
	readValue := func(name string) (string, error) {
		b, err := os.ReadFile(filepath.Join(secretsDir, filepath.Base(name)))
		return string(b), err
	}

	// Workload identity federation: a fresh token for our own ServiceAccount per exchange (TokenRequest API),
	// one source per (secret, settings), kept across grants reloads so cached access tokens survive.
	selfNS, selfSA := grantsNS, env("ANGBAND_SELF_SERVICE_ACCOUNT", "angband-authz")
	// Cap on how long minted tokens are cached (tests force refreshes with it). ANGBAND_WIF_MAX_CACHE is the 6b name.
	var maxCache time.Duration
	for _, name := range []string{"ANGBAND_MAX_TOKEN_CACHE", "ANGBAND_WIF_MAX_CACHE"} {
		if v := os.Getenv(name); v != "" {
			if maxCache, err = time.ParseDuration(v); err != nil {
				fatal(name, err)
			}
			break
		}
	}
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
	var wifMu sync.Mutex
	wifSources := map[string]*WIFSource{}
	newWIF := func(name string, cfg WIFConfig) CredentialSource {
		wifMu.Lock()
		defer wifMu.Unlock()
		k := name + "|" + cfg.key()
		if s, ok := wifSources[k]; ok {
			return s
		}
		s := NewWIFSource(name, cfg, mint, nil, log, maxCache)
		wifSources[k] = s
		return s
	}
	// GitHub App: one source per (secret, settings, key), so a rotated key or new scope starts a new cache.
	appSources := map[string]*GitHubAppSource{}
	newGitHubApp := func(name string, cfg GitHubAppConfig, key *rsa.PrivateKey) CredentialSource {
		wifMu.Lock()
		defer wifMu.Unlock()
		k := name + "|" + cfg.key() + "|" + keyID(key)
		if s, ok := appSources[k]; ok {
			return s
		}
		s := NewGitHubAppSource(name, cfg, key, nil, log, maxCache)
		appSources[k] = s
		return s
	}
	sources := Sources{WIF: newWIF, GitHubApp: newGitHubApp, ExtraTokenHosts: strings.Fields(strings.ReplaceAll(os.Getenv("ANGBAND_EXTRA_TOKEN_HOSTS"), ",", " "))}

	// Pods in the agent namespace → identity.
	podFactory := informers.NewSharedInformerFactoryWithOptions(client, 0, informers.WithNamespace(agentNS))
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

	// The grants ConfigMap → policy (swapped in one step; a bad file keeps the previous policy).
	load := func(o any) {
		cm := o.(*corev1.ConfigMap)
		p, err := ParseGrants([]byte(cm.Data["grants.yaml"]), readValue, sources)
		if err != nil {
			log.Error("grants rejected, keeping previous policy", "err", err, "resourceVersion", cm.ResourceVersion)
			return
		}
		for _, sec := range p.Secrets {
			if sec.Unavailable != "" {
				log.Warn("secret unavailable", "secret", sec.Name, "err", sec.Unavailable)
			}
		}
		srv.policy.Store(p)
		runs := []string{}
		for r := range p.Runs {
			runs = append(runs, r)
		}
		log.Info("grants loaded", "runs", runs, "secrets", len(p.Secrets), "resourceVersion", cm.ResourceVersion)
	}
	cmFactory := informers.NewSharedInformerFactoryWithOptions(client, 0, informers.WithNamespace(grantsNS),
		informers.WithTweakListOptions(func(o *metav1.ListOptions) { o.FieldSelector = "metadata.name=" + grantsCM }))
	cmInf := cmFactory.Core().V1().ConfigMaps().Informer()
	cmInf.AddEventHandler(cache.ResourceEventHandlerFuncs{
		AddFunc:    load,
		UpdateFunc: func(_, o any) { load(o) },
		DeleteFunc: func(any) {
			srv.policy.Store(&Policy{Runs: map[string]RunGrant{}})
			log.Warn("grants deleted: denying everything")
		},
	})

	lis, err := net.Listen("tcp", ":9000")
	if err != nil {
		fatal("listen", err)
	}
	g := grpc.NewServer()
	authv3.RegisterAuthorizationServer(g, srv)
	hs := health.NewServer()
	hs.SetServingStatus("", healthpb.HealthCheckResponse_NOT_SERVING)
	healthpb.RegisterHealthServer(g, hs)

	stop := make(chan struct{})
	podFactory.Start(stop)
	cmFactory.Start(stop)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		if !cache.WaitForCacheSync(ctx.Done(), podInf.HasSynced, cmInf.HasSynced) {
			fatal("cache sync", ctx.Err())
		}
		hs.SetServingStatus("", healthpb.HealthCheckResponse_SERVING)
		log.Info("caches synced, serving")
	}()

	log.Info("listening", "addr", ":9000", "agentNamespace", agentNS, "grants", grantsNS+"/"+grantsCM)
	if err := g.Serve(lis); err != nil {
		fatal("serve", err)
	}
}
