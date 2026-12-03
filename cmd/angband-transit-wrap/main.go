// Command angband-transit-wrap prepares a private key for import into the store's Transit engine (scripts/store.sh
// import-app-key): it reads the store's RSA wrapping key and the private key from files, and writes the import
// ciphertext (base64) to stdout, and the key's Transit type and public fingerprint to stderr ("rsa-2048 <fingerprint>").
// Only the store can unwrap the ciphertext. The key never appears on a command line or in output.
//
//	angband-transit-wrap WRAPPING-KEY.pem PRIVATE-KEY.pem > ciphertext 2> info
package main

import (
	"fmt"
	"os"

	"github.com/cheleb/angband-synth/internal/store"
)

func main() {
	if len(os.Args) != 3 {
		fmt.Fprintln(os.Stderr, "usage: angband-transit-wrap WRAPPING-KEY.pem PRIVATE-KEY.pem")
		os.Exit(2)
	}
	wrapping, err := os.ReadFile(os.Args[1])
	if err != nil {
		fail(err)
	}
	key, err := os.ReadFile(os.Args[2])
	if err != nil {
		fail(err)
	}
	k, err := store.ParseRSAPrivateKey(key)
	if err != nil {
		fail(err)
	}
	bits := k.N.BitLen()
	if bits != 2048 && bits != 3072 && bits != 4096 {
		fail(fmt.Errorf("an RSA key of %d bits: Transit takes 2048, 3072 or 4096", bits))
	}
	ct, err := store.ImportCiphertext(wrapping, key)
	clear(key)
	if err != nil {
		fail(err)
	}
	fmt.Print(ct)
	fmt.Fprintf(os.Stderr, "rsa-%d %s\n", bits, store.KeyID(&k.PublicKey))
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, "angband-transit-wrap:", err)
	os.Exit(1)
}
