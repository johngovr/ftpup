package config

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func TestSecretNeverFormatsPlaintext(t *testing.T) {
	s := NewSecret("1")
	if s.Reveal() != "1" {
		t.Fatalf("Reveal = %q", s.Reveal())
	}
	if s.IsEmpty() {
		t.Fatal("secret reported empty")
	}

	verbs := []string{"%s", "%v", "%q", "%+v", "%#v"}
	for _, verb := range verbs {
		if got := fmt.Sprintf(verb, s); strings.Contains(got, "1") || !strings.Contains(got, "***") {
			t.Fatalf("verb %s leaked or did not redact: %s", verb, got)
		}
	}
	if s.String() != "***" || s.GoString() != "***" {
		t.Fatalf("String=%q GoString=%q", s.String(), s.GoString())
	}

	// A Secret embedded in a struct must stay redacted too.
	secrets := &Secrets{FTPPassword: s}
	got := fmt.Sprintf("%+v", secrets)
	if strings.Contains(got, "1") || !strings.Contains(got, "***") {
		t.Fatalf("struct formatting leaked: %s", got)
	}

	raw, err := json.Marshal(secrets)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "1") || !strings.Contains(string(raw), "***") {
		t.Fatalf("json encoding leaked: %s", raw)
	}
}
