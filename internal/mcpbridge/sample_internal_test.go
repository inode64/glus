package mcpbridge

import (
	"path/filepath"
	"reflect"
	"testing"
)

// TestTheSamplePolicyKeepsTheDefaults checks that make install-mcp-policy grants what glus does without a file.
func TestTheSamplePolicyKeepsTheDefaults(t *testing.T) {
	t.Parallel()

	want, err := loadPolicy(filepath.Join(t.TempDir(), policyName), false)
	if err != nil {
		t.Fatal(err)
	}

	got, err := loadPolicy(filepath.Join("..", "..", "conf", policyName), false)
	if err != nil {
		t.Fatal(err)
	}

	// The sample writes its empty lists out, to show where the entries go.
	if len(got.Clients) > 0 || len(got.Redact) > 0 {
		t.Errorf("the sample sets clients %v and redactions %v", got.Clients, got.Redact)
	}

	got.Clients, got.Redact = want.Clients, want.Redact
	if !reflect.DeepEqual(got, want) {
		t.Errorf("the sample sets %+v; the defaults are %+v", got, want)
	}
}
