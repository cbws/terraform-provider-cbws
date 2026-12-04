package main

import (
	"crypto"
	"crypto/rsa"
	"io"
	"time"

	"github.com/ProtonMail/go-crypto/openpgp"
	"github.com/ProtonMail/go-crypto/openpgp/armor"
	"github.com/ProtonMail/go-crypto/openpgp/packet"
)

// entity builds the OpenPGP key of signer, with a single user ID. Everything in it derives from the
// signer's public key and created, including the self-signature's creation time, so building it
// again gives the same key ID and the same public key.
func entity(signer crypto.Signer, created time.Time, name, comment, email string) (*openpgp.Entity, error) {
	public := packet.NewRSAPublicKey(created, signer.Public().(*rsa.PublicKey))
	// packet.NewSignerPrivateKey only accepts concrete key types, but signing an RSA key goes
	// through crypto.Signer, so a key held elsewhere works when built by hand.
	private := &packet.PrivateKey{PublicKey: *public, PrivateKey: signer}
	e := &openpgp.Entity{
		PrimaryKey: &private.PublicKey,
		PrivateKey: private,
		Identities: map[string]*openpgp.Identity{},
	}
	deterministic := false
	config := &packet.Config{
		DefaultHash:                           crypto.SHA256,
		Time:                                  func() time.Time { return created },
		NonDeterministicSignaturesViaNotation: &deterministic,
	}
	if err := e.AddUserId(name, comment, email, config); err != nil {
		return nil, err
	}
	return e, nil
}

// writePublicKey writes the ASCII-armored public key of e, which is what the registries take.
func writePublicKey(w io.Writer, e *openpgp.Entity) error {
	a, err := armor.Encode(w, openpgp.PublicKeyType, nil)
	if err != nil {
		return err
	}
	if err := e.Serialize(a); err != nil {
		return err
	}
	return a.Close()
}

// detachSign writes a binary detached signature of message, the form the registries require for
// SHA256SUMS.sig.
func detachSign(w io.Writer, e *openpgp.Entity, message io.Reader) error {
	return openpgp.DetachSign(w, e, message, &packet.Config{DefaultHash: crypto.SHA256})
}
