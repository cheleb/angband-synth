package store

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
)

// ErrKeyExists is the store refusing to import a key under a name that has one: import makes a new key only (a new
// version is import_version, which angband-api's policy doesn't allow).
var ErrKeyExists = errors.New("store: a key of that name exists already")

// ImportKey imports an RSA private key (PEM) into the Transit engine at c.Mount as a new key, name: wrapped here for
// the store only, not exportable, signing only. It returns the key's fingerprint (KeyID), as angband-authz logs it.
// ErrKeyExists if the name is taken.
func (c *Client) ImportKey(ctx context.Context, name string, privateKeyPEM []byte) (string, error) {
	k, err := ParseRSAPrivateKey(privateKeyPEM)
	if err != nil {
		return "", err
	}
	bits := k.N.BitLen()
	if bits != 2048 && bits != 3072 && bits != 4096 {
		return "", fmt.Errorf("an RSA key of %d bits: Transit takes 2048, 3072 or 4096", bits)
	}
	err = c.withLogin(ctx, func(tok string) error {
		var w struct {
			Data struct {
				PublicKey string `json:"public_key"`
			} `json:"data"`
		}
		if err := c.call(ctx, http.MethodGet, c.Mount+"/wrapping_key", tok, nil, &w); err != nil {
			return err
		}
		ct, err := ImportCiphertext([]byte(w.Data.PublicKey), privateKeyPEM)
		if err != nil {
			return err
		}
		err = c.call(ctx, http.MethodPost, c.Mount+"/keys/"+name+"/import", tok, map[string]any{
			"ciphertext": ct, "type": fmt.Sprintf("rsa-%d", bits), "hash_function": "SHA256",
			"exportable": false, "allow_plaintext_backup": false}, nil)
		if err != nil && strings.Contains(err.Error(), "existing key") {
			return fmt.Errorf("%w: %s", ErrKeyExists, name)
		}
		return err
	})
	if err != nil {
		return "", err
	}
	return KeyID(&k.PublicKey), nil
}

// ErrNoKey is the store having no key of that name.
var ErrNoKey = errors.New("store: no key of that name")

// DeleteKey deletes a Transit key, with all its versions, for good: first it lets it be deleted, which an imported key
// isn't. ErrNoKey if there is none.
func (c *Client) DeleteKey(ctx context.Context, name string) error {
	return c.withLogin(ctx, func(tok string) error {
		err := c.call(ctx, http.MethodPost, c.Mount+"/keys/"+name+"/config", tok, map[string]any{"deletion_allowed": true}, nil)
		if err == nil {
			err = c.call(ctx, http.MethodDelete, c.Mount+"/keys/"+name, tok, nil, nil)
		}
		// Transit says a missing key with a 400, in words: "no existing key named …", "could not delete key; not found".
		if err != nil && (errors.Is(err, ErrNotFound) || strings.Contains(err.Error(), "no existing key") || strings.Contains(err.Error(), "; not found")) {
			return fmt.Errorf("%w: %s", ErrNoKey, name)
		}
		return err
	})
}
