package convert

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
)

func TestHTMLRoute_TooManyMediaFeatures(t *testing.T) {
	features := make(map[string]string, 65)
	for i := range 65 {
		features[fmt.Sprintf("feature-%d", i)] = "x"
	}
	value, err := json.Marshal(features)
	if err != nil {
		t.Fatalf("marshal media features: %v", err)
	}

	_, err = request(t, provision(t), "/forms/convert/html", map[string]string{"emulatedMediaFeatures": string(value)}, "page-1-html/index.html")
	wantStatus(t, err, http.StatusBadRequest, "too many media features, got 65, expected at most 64")
}
