package agent

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"

	"github.com/cheleb/angband-synth/internal/logsvc"
)

// LogsService is the chart's angband-logs, in angband-authz's namespace, as the service proxy and RBAC name its port.
const LogsService = "angband-logs:http"

// errDirect: angband-logs can't answer this caller (no token to pass on: a client certificate), or the cluster has
// none (an older chart). Its logs are then read directly, which only an admin may.
var errDirect = errors.New("read angband-authz's logs directly")

// Logs returns angband-authz's records for the agent since a time, in time order: through angband-logs (7g decision
// 13), which answers for this namespace only if Kubernetes says the caller may read pods' logs here.
func (c *Client) Logs(ctx context.Context, name string, since time.Time) ([]Decision, error) {
	cfg, err := LoadConfig(ctx, c.KC, c.Namespace)
	if err != nil {
		return nil, err
	}
	var out []Decision
	err = c.viaService(ctx, cfg, name, since, false, func(d Decision) { out = append(out, d) })
	if errors.Is(err, errDirect) {
		return c.directLogs(ctx, cfg, name, since)
	}
	slices.SortStableFunc(out, func(a, b Decision) int { return a.Time.Compare(b.Time) })
	return out, err
}

// Follow streams angband-authz's new records for the agent until ctx ends (as Logs).
func (c *Client) Follow(ctx context.Context, name string, emit func(Decision)) error {
	cfg, err := LoadConfig(ctx, c.KC, c.Namespace)
	if err != nil {
		return err
	}
	err = c.viaService(ctx, cfg, name, time.Time{}, true, emit)
	if errors.Is(err, errDirect) {
		return c.directFollow(ctx, cfg, name, emit)
	}
	if ctx.Err() != nil {
		return nil
	}
	return err
}

func (c *Client) viaService(ctx context.Context, cfg *Config, name string, since time.Time, follow bool, emit func(Decision)) error {
	if c.REST == nil {
		return errDirect
	}
	kc, err := kubernetes.NewForConfig(withTokenCopy(c.REST))
	if err != nil {
		return err
	}
	req := kc.CoreV1().RESTClient().Get().Namespace(cfg.Authz.Namespace).Resource("services").Name(LogsService).
		SubResource("proxy").Suffix(logsvc.Path).Param("namespace", c.Namespace).Param("agent", name)
	if follow {
		req = req.Param("follow", "true")
	} else {
		req = req.Param("since", since.UTC().Format(time.RFC3339Nano))
	}
	if !follow {
		req = req.Timeout(time.Minute)
	}
	rc, err := req.Stream(ctx)
	if err != nil {
		var se apierrors.APIStatus
		switch {
		case strings.Contains(err.Error(), logsvc.CodeNoToken), errors.As(err, &se) && se.Status().Code == http.StatusBadRequest:
			return errDirect // no token to pass on (the only 400 angband-logs gives the CLI, which always names a namespace)
		case errors.As(err, &se) && se.Status().Code == http.StatusNotFound:
			return errDirect // no angband-logs (an older chart)
		case errors.As(err, &se) && se.Status().Code == http.StatusForbidden:
			return fmt.Errorf("angband logs: forbidden: you may read decisions only for agents in a namespace where you may read pods' logs (%v)", err)
		}
		return fmt.Errorf("angband logs (%s in %s): %w", LogsService, cfg.Authz.Namespace, err)
	}
	defer func() { _ = rc.Close() }()
	sc := bufio.NewScanner(rc)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		if d, ok := decisionFor(sc.Text(), c.Namespace, name); ok {
			emit(d)
		}
	}
	if err := sc.Err(); err != nil && !errors.Is(err, io.EOF) && ctx.Err() == nil {
		return err
	}
	return nil
}

// withTokenCopy is cfg whose requests also carry their bearer token in logsvc.TokenHeader: the API server's service
// proxy consumes Authorization, and angband-logs asks Kubernetes who the caller is. The wrapper runs inside client-go's
// authentication (a static token, a token file, an exec plugin, impersonation), so it copies the header actually
// sent. A client certificate has no token: angband-logs then says so (logsvc.CodeNoToken).
func withTokenCopy(cfg *rest.Config) *rest.Config {
	c := rest.CopyConfig(cfg)
	c.Wrap(func(rt http.RoundTripper) http.RoundTripper { return tokenCopy{rt} })
	return c
}

type tokenCopy struct{ rt http.RoundTripper }

func (t tokenCopy) RoundTrip(r *http.Request) (*http.Response, error) {
	if tok, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer "); ok && tok != "" {
		r = r.Clone(r.Context())
		r.Header.Set(logsvc.TokenHeader, tok)
	}
	return t.rt.RoundTrip(r)
}
