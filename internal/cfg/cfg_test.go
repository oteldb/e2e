package cfg

import "testing"

func TestRegistryTagged(t *testing.T) {
	for _, tt := range []struct {
		image string
		want  bool
	}{
		{"oteldb/oteldb:e2e", false},
		{"alpine:3.20", false},
		{"10.0.0.1:5000/oteldb/oteldb:e2e", true},
		{"ghcr.io/oteldb/oteldb:e2e", true},
		{"localhost:5000/x:y", true},
	} {
		if got := RegistryTagged(tt.image); got != tt.want {
			t.Errorf("RegistryTagged(%q) = %v, want %v", tt.image, got, tt.want)
		}
	}
}

func TestInRegistry(t *testing.T) {
	// No registry configured is the default and must not touch the tag: that is what keeps the
	// suite on the `kind load` path.
	if got := inRegistry("", "oteldb/oteldb:e2e"); got != "oteldb/oteldb:e2e" {
		t.Errorf("unconfigured registry rewrote the tag: %q", got)
	}
	if got := inRegistry("10.0.0.1:5000", "oteldb/oteldb:e2e"); got != "10.0.0.1:5000/oteldb/oteldb:e2e" {
		t.Errorf("inRegistry = %q", got)
	}
	// An explicitly host-qualified override wins over the configured registry.
	if got := inRegistry("10.0.0.1:5000", "ghcr.io/oteldb/oteldb:e2e"); got != "ghcr.io/oteldb/oteldb:e2e" {
		t.Errorf("inRegistry overrode an explicit host: %q", got)
	}
}
