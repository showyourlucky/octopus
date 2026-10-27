package relay

import (
	"encoding/json"
	"testing"
)

func TestBuildChannelProbeBodyEscapesModelName(t *testing.T) {
	body, err := buildChannelProbeBody(`model"with\\special`, "1+2=?")
	if err != nil {
		t.Fatal(err)
	}
	var payload struct {
		Model string `json:"model"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		t.Fatalf("probe body is invalid JSON: %v", err)
	}
	if payload.Model != `model"with\\special` {
		t.Fatalf("model = %q", payload.Model)
	}
}
