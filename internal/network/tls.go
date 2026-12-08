package network

import (
	"crypto/tls"
	"errors"
	"fmt"
)

// TLS holds the certificate and key file paths for the panel; without them the panel speaks plain HTTP.
type TLS struct {
	Certificate string
	Key         string
}

// Enabled reports whether either file path was provided (Validate checks that both are present).
func (t TLS) Enabled() bool { return t.Certificate != "" || t.Key != "" }

// Validate requires the complete pair and checks that certificate and key load together.
func (t TLS) Validate() error {
	if !t.Enabled() {
		return nil
	}
	if t.Certificate == "" || t.Key == "" {
		return errors.New("-tls-cert e -tls-key andam juntos")
	}
	if _, err := tls.LoadX509KeyPair(t.Certificate, t.Key); err != nil {
		return fmt.Errorf("certificado TLS inválido: %w", err)
	}
	return nil
}
