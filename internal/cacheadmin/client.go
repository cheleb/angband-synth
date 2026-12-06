// Package cacheadmin is the CLI's client of angband-cache's admin API (angband cache ls | rm | stats), reached
// through the API server's service proxy: Kubernetes RBAC (Role angband-cache-admin) decides who may. It covers
// angband-cache only: hosts on an external repository manager are browsed and wiped with the manager's own tools.
package cacheadmin

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/client-go/kubernetes"

	"github.com/cheleb/angband-synth/internal/cache"
)

// DefaultService is the chart's cache.name.
const DefaultService = "angband-cache"

// Client talks to one angband-cache.
type Client struct {
	KC        kubernetes.Interface
	Namespace string // the egress namespace
	Service   string // default DefaultService
}

// proxyName is the Service's admin port, as the service proxy and RBAC name it (the Role lists this form).
func (c *Client) proxyName() string {
	s := c.Service
	if s == "" {
		s = DefaultService
	}
	return s + ":admin"
}

func (c *Client) do(ctx context.Context, method, path string, params map[string]string, out any) error {
	rc := c.KC.CoreV1().RESTClient()
	req := rc.Get()
	if method == "DELETE" {
		req = rc.Delete()
	}
	req = req.Namespace(c.Namespace).Resource("services").Name(c.proxyName()).SubResource("proxy").Suffix(path)
	for k, v := range params {
		req = req.Param(k, v)
	}
	b, err := req.DoRaw(ctx)
	if err != nil {
		switch {
		case apierrors.IsForbidden(err):
			return fmt.Errorf("angband-cache in %s: forbidden: your user needs the Role angband-cache-admin there (%v)", c.Namespace, err)
		case apierrors.IsNotFound(err) || apierrors.IsServiceUnavailable(err):
			return fmt.Errorf("angband-cache in %s: not found or not serving (is a provider cache: true?): %v", c.Namespace, err)
		}
		return fmt.Errorf("angband-cache in %s: %w: %s", c.Namespace, err, strings.TrimSpace(string(b)))
	}
	return json.Unmarshal(b, out)
}

// Stats is /stats.
func (c *Client) Stats(ctx context.Context) (*cache.StatsResponse, error) {
	var s cache.StatsResponse
	return &s, c.do(ctx, "GET", "stats", nil, &s)
}

// List is /entries under prefix, at most limit (0: all).
func (c *Client) List(ctx context.Context, prefix string, limit int) (*cache.ListResponse, error) {
	var l cache.ListResponse
	return &l, c.do(ctx, "GET", "entries", map[string]string{"prefix": prefix, "limit": strconv.Itoa(limit)}, &l)
}

// Delete removes the entries under prefix; an empty prefix only with all.
func (c *Client) Delete(ctx context.Context, prefix string, all bool) (*cache.DeleteResponse, error) {
	if prefix == "" && !all {
		return nil, fmt.Errorf("an empty prefix wipes the whole cache: say all")
	}
	p := map[string]string{"prefix": prefix}
	if all {
		p["all"] = "true"
	}
	var d cache.DeleteResponse
	return &d, c.do(ctx, "DELETE", "entries", p, &d)
}

// CheckPrefix refuses a prefix whose host angband-cache doesn't serve, so that a host on an external repository
// manager (or not cached at all) gets an answer instead of an empty list. A prefix without "/" may be part of a
// host name. hosts empty (an older angband-cache): no check.
func CheckPrefix(prefix string, hosts []string) error {
	if prefix == "" || len(hosts) == 0 {
		return nil
	}
	h, _, full := strings.Cut(prefix, "/")
	if full && slices.Contains(hosts, h) {
		return nil
	}
	if !full && slices.ContainsFunc(hosts, func(x string) bool { return strings.HasPrefix(x, h) }) {
		return nil
	}
	return fmt.Errorf("%s isn't served by angband-cache (it serves %s): a host on an external repository manager is "+
		"browsed and wiped with the manager's own tools; a host not cached isn't stored anywhere", h, strings.Join(hosts, ", "))
}
