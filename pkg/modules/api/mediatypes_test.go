package api

import (
	"mime"
	"testing"
)

func TestRegisterMediaTypes(t *testing.T) {
	err := registerMediaTypes()
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}

	for ext := range mediaTypes {
		if mime.TypeByExtension(ext) == "" {
			t.Errorf("expected a media type for %q", ext)
		}
	}
}
