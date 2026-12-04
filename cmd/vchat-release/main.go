// Command vchat-release creates the publisher key and signs V-Chat releases
// so that installed copies accept them as network updates.
//
//	vchat-release keygen <private-key-file>
//	vchat-release sign -key <private-key-file> -version 0.4.0 [-platform windows-amd64] <exe>
//	vchat-release verify <exe>
//	vchat-release portable [-out V-Chat-portable.zip] <exe>
//
// Keep the private key file secret and outside the repository: whoever has
// it can publish updates to every V-Chat on the network.
package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/Jeffiston/V-Chat/internal/update"
)

func main() {
	if len(os.Args) < 2 {
		usage()
	}
	var err error
	switch os.Args[1] {
	case "keygen":
		err = keygen(os.Args[2:])
	case "sign":
		err = sign(os.Args[2:])
	case "verify":
		err = verify(os.Args[2:])
	case "portable":
		err = portable(os.Args[2:])
	default:
		usage()
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, `usage:
  vchat-release keygen <private-key-file>
  vchat-release sign -key <private-key-file> -version <x.y.z> [-platform windows-amd64] <exe>
  vchat-release verify <exe>
  vchat-release portable [-out <zip>] [-folder V-Chat] [-name vchat.exe] <exe>`)
	os.Exit(2)
}

func keygen(args []string) error {
	if len(args) != 1 {
		usage()
	}
	path := args[0]
	if _, err := os.Stat(path); err == nil {
		return fmt.Errorf("%s already exists; refusing to overwrite a signing key", path)
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	if err := os.WriteFile(path, []byte(base64.StdEncoding.EncodeToString(priv.Seed())+"\n"), 0o600); err != nil {
		return err
	}
	fmt.Printf(`Private key written to %s
Keep it secret, back it up, and never commit it.

Public key (put this line into internal/update/publisher.pub and commit it):

%s
`, path, base64.StdEncoding.EncodeToString(pub))
	return nil
}

func loadKey(path string) (ed25519.PrivateKey, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	seed, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(b)))
	if err != nil || len(seed) != ed25519.SeedSize {
		return nil, errors.New("not a V-Chat signing key")
	}
	return ed25519.NewKeyFromSeed(seed), nil
}

func sign(args []string) error {
	fs := flag.NewFlagSet("sign", flag.ExitOnError)
	keyPath := fs.String("key", "", "private key file")
	ver := fs.String("version", "", "version of the build, e.g. 0.4.0 (must match -X ...core.Version)")
	platform := fs.String("platform", "windows-amd64", "GOOS-GOARCH of the executable")
	force := fs.Bool("force", false, "sign even if the key does not match publisher.pub")
	_ = fs.Parse(args)
	if fs.NArg() != 1 || *keyPath == "" || *ver == "" {
		usage()
	}
	exe := fs.Arg(0)
	priv, err := loadKey(*keyPath)
	if err != nil {
		return err
	}
	if pub := update.PublisherKey(); !bytes.Equal(pub, priv.Public().(ed25519.PublicKey)) && !*force {
		return errors.New("this key does not match internal/update/publisher.pub (builds would reject the update); use -force to sign anyway")
	}
	exeBytes, err := os.ReadFile(exe)
	if err != nil {
		return err
	}
	if !bytes.Contains(exeBytes, []byte(*ver)) {
		return fmt.Errorf("version %q does not appear in %s; build it with -ldflags \"-X github.com/Jeffiston/V-Chat/internal/core.Version=%s\"", *ver, exe, *ver)
	}
	hash, size, err := update.HashFile(exe)
	if err != nil {
		return err
	}
	m := &update.Manifest{Version: strings.TrimPrefix(*ver, "v"), Platform: *platform, SHA256: hash, Size: size, Released: time.Now().UnixMilli()}
	m.Sign(priv)
	if err := os.WriteFile(update.SigPath(exe), m.JSON(), 0o644); err != nil {
		return err
	}
	fmt.Printf("signed %s: V-Chat %s for %s (%d bytes)\nwrote %s\n", exe, m.Version, m.Platform, size, update.SigPath(exe))
	return nil
}

func verify(args []string) error {
	if len(args) != 1 {
		usage()
	}
	exe := args[0]
	b, err := os.ReadFile(update.SigPath(exe))
	if err != nil {
		return err
	}
	m, err := update.ParseManifest(b)
	if err != nil {
		return err
	}
	if err := m.Verify(update.PublisherKey()); err != nil {
		return err
	}
	hash, size, err := update.HashFile(exe)
	if err != nil {
		return err
	}
	if hash != m.SHA256 || size != m.Size {
		return errors.New("the executable does not match its signature (modified or wrong file)")
	}
	fmt.Printf("OK: %s is V-Chat %s for %s, signed by the publisher\n", exe, m.Version, m.Platform)
	return nil
}
