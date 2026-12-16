package sshserver

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"errors"
	"os"

	gossh "golang.org/x/crypto/ssh"

	"github.com/markmals/hangar/internal/failure"
)

// loadOrGenerateHostKey reads the host key at path, generating an ed25519 key
// readable only by the service when there is none yet.
func loadOrGenerateHostKey(path string) (gossh.Signer, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return generateHostKey(path)
	}
	if err != nil {
		return nil, hostKeyFailure(path, err)
	}
	signer, err := gossh.ParsePrivateKey(data)
	if err != nil {
		return nil, hostKeyFailure(path, err)
	}
	return signer, nil
}

func generateHostKey(path string) (gossh.Signer, error) {
	_, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, failure.New(failure.Internal, "generate an SSH host key: %v", err)
	}
	block, err := gossh.MarshalPrivateKey(private, "hangar")
	if err != nil {
		return nil, failure.New(failure.Internal, "encode the SSH host key: %v", err)
	}
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return nil, hostKeyFailure(path, err)
	}
	_, err = file.Write(pem.EncodeToMemory(block))
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		os.Remove(path)
		return nil, hostKeyFailure(path, err)
	}
	return gossh.NewSignerFromKey(private)
}

func hostKeyFailure(path string, err error) *failure.Error {
	return failure.New(failure.PreconditionFailed, "cannot use the SSH host key %s: %v", path, err).With("file", path)
}
