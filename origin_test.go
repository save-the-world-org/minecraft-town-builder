package main

import (
	"net/http/httptest"
	"testing"
)

// Behind the platform's edge a request reaches the builder under an internal
// address, while the browser's Origin names the public one.
func TestSameOriginBehindTheEdge(t *testing.T) {
	for _, c := range []struct {
		headers map[string]string
		want    bool
	}{
		{map[string]string{"Sec-Fetch-Site": "same-origin"}, true},
		{map[string]string{"X-Forwarded-Host": "builder.example.com"}, true},
		{map[string]string{}, false},
		{map[string]string{"Sec-Fetch-Site": "cross-site", "X-Forwarded-Host": "builder.example.com"}, false},
		{map[string]string{"Sec-Fetch-Site": "same-site", "X-Forwarded-Host": "builder.example.com"}, false},
		{map[string]string{"X-Forwarded-Host": "builder.example.com.evil.example"}, false},
	} {
		r := httptest.NewRequest("POST", "http://minecraft-town-builder.internal:8080/build", nil)
		r.Header.Set("Origin", "https://builder.example.com")
		for k, v := range c.headers {
			r.Header.Set(k, v)
		}
		if got := sameOrigin(r); got != c.want {
			t.Errorf("with %v: sameOrigin is %v", c.headers, got)
		}
	}
}
