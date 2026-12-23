package update

import (
	"bytes"
	"crypto/sha512"
	"encoding/pem"
	"errors"

	"golang.org/x/crypto/ssh"
)

// Namespace keeps signatures for other things from counting here.
const Namespace = "outcast-release"

var errForged = errors.New("it is not signed with the key of Outcast")

// verify checks a signature that ssh-keygen -Y sign made. The format is in
// PROTOCOL.sshsig of OpenSSH.
func verify(key string, msg []byte, signature string) error {
	pub, _, _, _, err := ssh.ParseAuthorizedKey([]byte(key))
	if err != nil {
		return errors.New("this program has no key to check releases with")
	}
	block, _ := pem.Decode([]byte(signature))
	if block == nil || block.Type != "SSH SIGNATURE" {
		return errForged
	}
	var s struct {
		Magic     [6]byte
		Version   uint32
		PublicKey []byte
		Namespace string
		Reserved  string
		Hash      string
		Signature []byte
	}
	if err := ssh.Unmarshal(block.Bytes, &s); err != nil {
		return errForged
	}
	if string(s.Magic[:]) != "SSHSIG" || s.Version != 1 || s.Namespace != Namespace || s.Hash != "sha512" || !bytes.Equal(s.PublicKey, pub.Marshal()) {
		return errForged
	}
	var sig ssh.Signature
	if err := ssh.Unmarshal(s.Signature, &sig); err != nil {
		return errForged
	}
	sum := sha512.Sum512(msg)
	if pub.Verify(signedText(s.Reserved, sum[:]), &sig) != nil {
		return errForged
	}
	return nil
}

func signedText(reserved string, sum []byte) []byte {
	return append([]byte("SSHSIG"), ssh.Marshal(struct {
		Namespace, Reserved, Hash string
		Sum                       []byte
	}{Namespace, reserved, "sha512", sum})...)
}
