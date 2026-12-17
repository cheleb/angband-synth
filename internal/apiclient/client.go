// Package apiclient is a client of angband-api (api/openapi.yaml), for the CLI: JSON calls, problems as errors, the
// streams (a start's steps, a run's output, an agent's decisions) and exec (api/exec.md). It answers in
// internal/agent's types, so a command prints the same whichever way it went.
package apiclient

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/cheleb/angband-synth/internal/api/gen"
)

// Client calls angband-api.
type Client struct {
	Base   string // https://host[:port], without /v1
	Token  string
	Agent  string // the Angband-Client header: name/version
	HTTP   *http.Client
	dialer *net.Dialer
	tls    *tls.Config
	addr   string
	// Organization: Runs and Output are the organization's runs, not the user's (an admin's to read).
	Organization bool
}

// Options say how to reach the API.
type Options struct {
	URL   string
	Token string
	CA    []byte // PEM: trusted in place of the system's roots when set
	// Address, when set, is dialed in place of the URL's host (a port-forward, a name not in DNS yet). TLS still
	// checks the URL's name.
	Address string
	Agent   string
}

// New is a client from options.
func New(o Options) (*Client, error) {
	u, err := url.Parse(strings.TrimSuffix(o.URL, "/"))
	if err != nil || u.Scheme != "https" || u.Host == "" || (u.Path != "" && u.Path != "/v1") {
		return nil, fmt.Errorf("%q: want https://host[:port]", o.URL)
	}
	u.Path = ""
	c := &Client{Base: u.String(), Token: o.Token, Agent: o.Agent, dialer: &net.Dialer{Timeout: 15 * time.Second},
		tls: &tls.Config{MinVersion: tls.VersionTLS12}, addr: o.Address}
	if len(o.CA) > 0 {
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(o.CA) {
			return nil, errors.New("the CA: no PEM certificate in it")
		}
		c.tls.RootCAs = pool
	}
	tr := &http.Transport{TLSClientConfig: c.tls, DialContext: c.dial, ForceAttemptHTTP2: true,
		ResponseHeaderTimeout: 0, IdleConnTimeout: 90 * time.Second}
	c.HTTP = &http.Client{Transport: tr}
	return c, nil
}

func (c *Client) dial(ctx context.Context, network, addr string) (net.Conn, error) {
	if c.addr != "" {
		addr = c.addr
	}
	return c.dialer.DialContext(ctx, network, addr)
}

// Problem is an error the API answered (RFC 9457): its code, and what to do in its detail.
type Problem struct {
	Status int
	Code   gen.ProblemCode
	Detail string
}

func (p *Problem) Error() string {
	if p.Detail != "" {
		return p.Detail
	}
	return fmt.Sprintf("angband-api: %d %s", p.Status, p.Code)
}

// ProblemOf reads an API problem, whatever the error wraps.
func ProblemOf(err error) (*Problem, bool) {
	var p *Problem
	ok := errors.As(err, &p)
	return p, ok
}

func problemFrom(g gen.Problem) *Problem {
	p := &Problem{Status: g.Status, Code: g.Code}
	if g.Detail != nil {
		p.Detail = *g.Detail
	}
	return p
}

// request makes a call under /v1. body, if not nil, is sent as JSON.
func (c *Client) request(ctx context.Context, method, path string, q url.Values, body any, accept string) (*http.Request, error) {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		rd = bytes.NewReader(b)
	}
	u := c.Base + "/v1" + path
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, method, u, rd)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Accept", accept)
	if c.Agent != "" {
		req.Header.Set("Angband-Client", c.Agent)
	}
	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}
	return req, nil
}

// do sends the request and returns the response if it is a success; an error answer becomes a *Problem.
func (c *Client) do(req *http.Request) (*http.Response, error) {
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, fmt.Errorf("angband-api at %s: %w", c.Base, err)
	}
	if resp.StatusCode/100 == 2 {
		return resp, nil
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<16))
	var g gen.Problem
	if json.Unmarshal(b, &g) == nil && g.Code != "" {
		return nil, problemFrom(g)
	}
	return nil, &Problem{Status: resp.StatusCode, Code: gen.Internal,
		Detail: fmt.Sprintf("angband-api at %s answered %s: %s", c.Base, resp.Status, strings.TrimSpace(string(b)))}
}

// call is a JSON call: out, if not nil, receives the answer.
func (c *Client) call(ctx context.Context, method, path string, q url.Values, body, out any) error {
	req, err := c.request(ctx, method, path, q, body, "application/json")
	if err != nil {
		return err
	}
	resp, err := c.do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if out == nil {
		_, _ = io.Copy(io.Discard, resp.Body)
		return nil
	}
	if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
		return fmt.Errorf("angband-api: %s %s: %w", method, path, err)
	}
	return nil
}

// events reads server-sent events until the stream ends; each one goes to on, which may stop the stream with an
// error.
func events(r io.Reader, on func(name string, data []byte) error) error {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	var name string
	var data []byte
	for sc.Scan() {
		line := sc.Text()
		switch {
		case strings.HasPrefix(line, "event:"):
			name = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
		case strings.HasPrefix(line, "data:"):
			data = append(data, strings.TrimPrefix(strings.TrimPrefix(line, "data:"), " ")...)
		case line == "":
			if name != "" || len(data) > 0 {
				if name == "" {
					name = "message"
				}
				if err := on(name, data); err != nil {
					return err
				}
			}
			name, data = "", nil
		}
	}
	return sc.Err()
}

// errorEvent reads an error event's problem.
func errorEvent(data []byte) error {
	var g gen.Problem
	if err := json.Unmarshal(data, &g); err != nil || g.Code == "" {
		return fmt.Errorf("angband-api: an error event that isn't a problem: %s", data)
	}
	return problemFrom(g)
}
