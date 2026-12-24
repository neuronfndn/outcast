package atproto

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/neuronfndn/outcast/internal/id"
)

// KeyFile is in the data folder. Backups leave it out, so that nobody who gets
// hold of one can act for people. After a restore they allow it once more.
const KeyFile = "atproto.key"

const seedSize = 32

// keys are what this Cast signs in with at providers, and what it encrypts the
// access of people with.
type keys struct {
	sign *ecdsa.PrivateKey
	kid  string
	seal cipher.AEAD
}

func loadKeys(file string) (*keys, error) {
	seed, err := os.ReadFile(file)
	if errors.Is(err, fs.ErrNotExist) {
		seed, err = makeSeed(file)
	}
	if err != nil {
		return nil, err
	}
	if len(seed) != seedSize {
		return nil, fmt.Errorf("%s is damaged. Without it, people have to allow this Cast to write to their accounts again; remove it for that", file)
	}
	k := &keys{}
	for i := 0; k.sign == nil; i++ { // hardly any number is too large to be a key
		raw, err := hkdf.Key(sha256.New, seed, nil, fmt.Sprint("outcast client key ", i), 32)
		if err != nil {
			return nil, err
		}
		if k.sign, err = ecdsa.ParseRawPrivateKey(elliptic.P256(), raw); err != nil && i > 10 {
			return nil, err
		}
	}
	raw, err := hkdf.Key(sha256.New, seed, nil, "outcast access", 32)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(raw)
	if err != nil {
		return nil, err
	}
	if k.seal, err = cipher.NewGCMWithRandomNonce(block); err != nil {
		return nil, err
	}
	pub, err := publicJWK(k.sign)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256([]byte(pub["x"] + "." + pub["y"]))
	k.kid = b64(sum[:12])
	return k, nil
}

// makeSeed never leaves half a file behind.
func makeSeed(file string) ([]byte, error) {
	seed := make([]byte, seedSize)
	rand.Read(seed)
	f, err := os.CreateTemp(filepath.Dir(file), KeyFile+"-*") // only its owner can read it
	if err != nil {
		return nil, err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(seed)
	if err = errors.Join(err, f.Sync(), f.Close()); err != nil {
		return nil, err
	}
	return seed, os.Rename(f.Name(), file)
}

func publicJWK(k *ecdsa.PrivateKey) (map[string]string, error) {
	pub, err := k.PublicKey.Bytes() // 4, then x and y
	if err != nil {
		return nil, err
	}
	return map[string]string{"kty": "EC", "crv": "P-256", "x": b64(pub[1:33]), "y": b64(pub[33:])}, nil
}

// jwk is the public key that this Cast tells providers.
func (k *keys) jwk() map[string]string {
	v, err := publicJWK(k.sign)
	if err != nil {
		return nil // it worked in loadKeys
	}
	v["kid"], v["use"], v["alg"] = k.kid, "sig", "ES256"
	return v
}

// assertion proves to one provider that a request is from this Cast.
func (k *keys) assertion(client, issuer string) (string, error) {
	now := time.Now().Unix()
	return token(k.sign, map[string]any{"typ": "JWT", "alg": "ES256", "kid": k.kid}, map[string]any{"iss": client, "sub": client, "aud": issuer, "jti": id.New(), "iat": now, "exp": now + 60})
}

// token is a JWT signed with ES256.
func token(key *ecdsa.PrivateKey, head, claims map[string]any) (string, error) {
	h, err := json.Marshal(head)
	if err != nil {
		return "", err
	}
	c, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}
	text := b64(h) + "." + b64(c)
	sum := sha256.Sum256([]byte(text))
	r, v, err := ecdsa.Sign(rand.Reader, key, sum[:])
	if err != nil {
		return "", err
	}
	sig := make([]byte, 64)
	r.FillBytes(sig[:32])
	v.FillBytes(sig[32:])
	return text + "." + b64(sig), nil
}
