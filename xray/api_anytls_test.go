package xray

import (
	"strings"
	"testing"
)

func TestAddUserAnyTLSSupported(t *testing.T) {
	api := &XrayAPI{}
	err := api.AddUser("anytls", "inbound-8443", map[string]any{
		"email":    "alice",
		"password": "secret",
	})
	if err == nil {
		t.Fatalf("expected error without initialized HandlerServiceClient")
	}
	if !strings.Contains(err.Error(), "HandlerServiceClient is not initialized") {
		t.Fatalf("unexpected error (expected HandlerServiceClient check): %v", err)
	}
}
