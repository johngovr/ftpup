package config

import "fmt"

// Secret wraps a credential read from the environment. It exists so the
// plaintext can only reach the code that performs authentication: every
// formatting verb renders "***", so a Secret can never leak into a log line,
// an error message or a report. Use Reveal to obtain the plaintext.
type Secret struct {
	value string
}

// NewSecret wraps a plaintext credential.
func NewSecret(v string) Secret { return Secret{value: v} }

// Reveal returns the plaintext credential for authentication.
func (s Secret) Reveal() string { return s.value }

// IsEmpty reports whether the secret holds no value.
func (s Secret) IsEmpty() bool { return s.value == "" }

func (s Secret) String() string   { return "***" }
func (s Secret) GoString() string { return "***" }

// Format implements fmt.Formatter so every verb (%s, %q, %v, %+v, %#v, ...)
// redacts the value instead of printing it.
func (s Secret) Format(state fmt.State, verb rune) {
	fmt.Fprint(state, "***")
}

// MarshalJSON keeps a Secret out of any accidental JSON encoding.
func (s Secret) MarshalJSON() ([]byte, error) { return []byte(`"***"`), nil }
