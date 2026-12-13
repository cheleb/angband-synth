package store

import (
	"context"
	"errors"
	"net/http"
	"time"
)

// PutKV stores value as a new version of the KV (version 2) entry at path, in the field External Secrets reads
// (value), and returns when.
func (c *Client) PutKV(ctx context.Context, path, value string) (time.Time, error) {
	var out struct {
		Data struct {
			CreatedTime time.Time `json:"created_time"`
		} `json:"data"`
	}
	err := c.withLogin(ctx, func(tok string) error {
		return c.call(ctx, http.MethodPost, c.Mount+"/data/"+path, tok, map[string]any{"data": map[string]string{"value": value}}, &out)
	})
	return out.Data.CreatedTime, err
}

// GetKV is the value of the KV entry at path, its latest version's. ErrNotFound if there is none.
func (c *Client) GetKV(ctx context.Context, path string) (string, error) {
	var out struct {
		Data struct {
			Data map[string]string `json:"data"`
		} `json:"data"`
	}
	if err := c.withLogin(ctx, func(tok string) error {
		return c.call(ctx, http.MethodGet, c.Mount+"/data/"+path, tok, nil, &out)
	}); err != nil {
		return "", err
	}
	v, ok := out.Data.Data["value"]
	if !ok {
		return "", ErrNotFound
	}
	return v, nil
}

// KVUpdated is when the entry at path was last written, from its metadata: never its value. ErrNotFound if there is
// none, or its latest version was deleted.
func (c *Client) KVUpdated(ctx context.Context, path string) (time.Time, error) {
	var out struct {
		Data struct {
			Current  int `json:"current_version"`
			Versions map[int]struct {
				CreatedTime  time.Time `json:"created_time"`
				DeletionTime string    `json:"deletion_time"`
				Destroyed    bool      `json:"destroyed"`
			} `json:"versions"`
		} `json:"data"`
	}
	if err := c.withLogin(ctx, func(tok string) error {
		return c.call(ctx, http.MethodGet, c.Mount+"/metadata/"+path, tok, nil, &out)
	}); err != nil {
		return time.Time{}, err
	}
	v, ok := out.Data.Versions[out.Data.Current]
	if !ok || v.Destroyed || v.DeletionTime != "" {
		return time.Time{}, ErrNotFound
	}
	return v.CreatedTime, nil
}

// DeleteKV removes the entry at path with all its versions. One that isn't there is no error.
func (c *Client) DeleteKV(ctx context.Context, path string) error {
	err := c.withLogin(ctx, func(tok string) error {
		return c.call(ctx, http.MethodDelete, c.Mount+"/metadata/"+path, tok, nil, nil)
	})
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	return err
}
