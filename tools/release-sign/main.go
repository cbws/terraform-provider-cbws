// Command release-sign signs release files with an RSA key in Vault transit, as OpenPGP, so the
// Terraform and OpenTofu registries can verify them. The private key never leaves Vault: the tool
// reads the key's public half, builds the OpenPGP key around it, and has Vault sign each digest.
//
//	release-sign [flags] public-key            writes the armored public key to stdout
//	release-sign [flags] sign FILE...          writes FILE.sig, a binary detached signature, for each
//
// It reads VAULT_ADDR, and VAULT_TOKEN or, with -role, a JWT from VAULT_ID_TOKEN to log in with.
package main

import (
	"context"
	"flag"
	"fmt"
	"net/http"
	"os"
	"time"

	"github.com/ProtonMail/go-crypto/openpgp"
)

func main() {
	if err := run(context.Background(), os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "release-sign:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("release-sign", flag.ContinueOnError)
	var (
		mount    = flags.String("mount", "", "mount path of the transit engine")
		key      = flags.String("key", "", "name of the transit key")
		version  = flags.Int("key-version", 0, "version of the transit key, 0 for the latest")
		authPath = flags.String("auth-path", "", "mount path of the JWT auth method to log in on with VAULT_ID_TOKEN")
		role     = flags.String("role", "", "JWT auth role to log in as; without it VAULT_TOKEN is used")
		name     = flags.String("name", "", "name of the OpenPGP user ID")
		comment  = flags.String("comment", "", "comment of the OpenPGP user ID")
		email    = flags.String("email", "", "email address of the OpenPGP user ID")
	)
	if err := flags.Parse(args); err != nil {
		return err
	}
	if *mount == "" || *key == "" || *name == "" {
		return fmt.Errorf("-mount, -key and -name are required")
	}
	if flags.NArg() == 0 {
		return fmt.Errorf("expected a command: public-key or sign")
	}

	v := &vault{
		addr:   os.Getenv("VAULT_ADDR"),
		token:  os.Getenv("VAULT_TOKEN"),
		client: &http.Client{Timeout: 30 * time.Second},
	}
	if v.addr == "" {
		return fmt.Errorf("VAULT_ADDR is not set")
	}
	if *role != "" {
		jwt := os.Getenv("VAULT_ID_TOKEN")
		if jwt == "" || *authPath == "" {
			return fmt.Errorf("-role needs -auth-path and VAULT_ID_TOKEN")
		}
		if err := v.login(ctx, *authPath, *role, jwt); err != nil {
			return err
		}
	}
	if v.token == "" {
		return fmt.Errorf("no Vault token: set VAULT_TOKEN, or -role with VAULT_ID_TOKEN")
	}

	signer, err := readTransitKey(ctx, v, *mount, *key, *version)
	if err != nil {
		return err
	}
	e, err := entity(signer, signer.created, *name, *comment, *email)
	if err != nil {
		return fmt.Errorf("building the OpenPGP key: %w", err)
	}
	fmt.Fprintf(os.Stderr, "transit key %s/%s version %d is OpenPGP key %X\n", *mount, *key, signer.version, e.PrimaryKey.Fingerprint)

	switch cmd := flags.Arg(0); cmd {
	case "public-key":
		return writePublicKey(os.Stdout, e)
	case "sign":
		for _, path := range flags.Args()[1:] {
			if err := signFile(e, path); err != nil {
				return err
			}
		}
		return nil
	default:
		return fmt.Errorf("unknown command %q", cmd)
	}
}

func signFile(e *openpgp.Entity, path string) error {
	in, err := os.Open(path)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(path + ".sig")
	if err != nil {
		return err
	}
	if err := detachSign(out, e, in); err != nil {
		out.Close()
		return fmt.Errorf("signing %s: %w", path, err)
	}
	return out.Close()
}
