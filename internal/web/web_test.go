package web

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/enoraminc/landgrid/registry"
)

func square(x, w float64) string {
	return fmt.Sprintf(`{"type":"Polygon","coordinates":[[[%[1]v,45],[%[2]v,45],[%[2]v,45.001],[%[1]v,45.001],[%[1]v,45]]]}`, x, x+w)
}

func call(h http.Handler, method, path, body string, headers ...string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, "http://localhost:8080"+path, strings.NewReader(body))
	for i := 0; i < len(headers); i += 2 {
		if headers[i] == "Host" {
			req.Host = headers[i+1]
		}
		req.Header.Set(headers[i], headers[i+1])
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

func TestAPI(t *testing.T) {
	h := Handler(registry.New())
	for i, tc := range []struct {
		method, path, body string
		status             int
		contains           string
	}{
		{"POST", "/api/parcels", `{"by":"ann","owner":"Oak Farm","title":"D-1","shape":` + square(0, .002) + `}`, 201, `"id":"P-0001"`},
		{"POST", "/api/parcels", `{"by":"bob","owner":"Elm Farm","title":"D-2","shape":` + square(.001, .002) + `}`, 409, "P-0001"},
		{"POST", "/api/parcels", `{"by":"bob","owner":"Elm Farm","title":"D-2"}`, 400, "shape"},
		{"POST", "/api/parcels", `{"by":"bob","shape":{"type":"Point"}}`, 400, "Polygon"},
		{"POST", "/api/parcels", `{"by":"bob","colour":"red"}`, 400, "colour"},
		{"POST", "/api/parcels", `{} {}`, 400, "after"},
		{"POST", "/api/parcels", `{"by":"` + strings.Repeat("x", maxBody) + `"}`, 413, "too large"},
		{"POST", "/api/parcels/P-0001/subdivide", `{"by":"ann","parts":[` + square(0, .001) + `]}`, 400, "two parts"},
		{"POST", "/api/parcels/P-0001/subdivide", `{"by":"ann","parts":[` + square(0, .001) + `,` + square(.0011, .0009) + `]}`, 422, "not covered"},
		{"POST", "/api/parcels/P-0001/subdivide", `{"by":"ann","parts":[` + square(0, .001) + `,` + square(.001, .001) + `]}`, 201, `"id":"P-0003"`},
		{"GET", "/api/parcels/P-0002/neighbours", "", 200, `["P-0003"]`},
		{"GET", "/api/parcels/P-0002/history", "", 200, `"op":"subdivide"`},
		{"GET", "/api/parcels/P-0001", "", 200, `"state":"subdivided"`},
		{"GET", "/api/parcels/P-9999", "", 404, "not found"},
		{"POST", "/api/parcels/P-0002/transfer", `{"by":"ann","owner":"Elm Farm","title":"D-3"}`, 201, `"id":"T-0001"`},
		{"POST", "/api/transfers/T-0001/approve", `{"by":"ann"}`, 403, "may not approve"},
		{"POST", "/api/transfers/T-0001/reject", `{"by":"bob","reason":"no deed"}`, 201, `"rejected"`},
		{"POST", "/api/transfers/T-0001/approve", `{"by":"bob"}`, 409, "already"},
		{"POST", "/api/merge", `{"by":"ann","ids":["P-0002","P-0003"],"title":"D-4"}`, 201, `"id":"P-0004"`},
		{"GET", "/api/parcels", "", 200, `"P-0004"`},
		{"GET", "/api/transfers", "", 200, `"T-0001"`},
		{"GET", "/api/journal", "", 200, `"seq":5`},
		{"GET", "/", "", 200, "<!doctype html>"},
		{"GET", "/nothing", "", 404, ""},
		{"DELETE", "/api/parcels", "", 405, ""},
	} {
		w := call(h, tc.method, tc.path, tc.body)
		if w.Code != tc.status || !strings.Contains(w.Body.String(), tc.contains) {
			t.Errorf("%d: %s %s: got %d %.200s, want %d with %q", i, tc.method, tc.path, w.Code, w.Body, tc.status, tc.contains)
		}
	}
	var parcels []registry.Parcel
	if err := json.Unmarshal(call(h, "GET", "/api/parcels", "").Body.Bytes(), &parcels); err != nil || len(parcels) != 1 {
		t.Errorf("%d parcels, %v", len(parcels), err)
	}
}

func TestHeadersAreSet(t *testing.T) {
	h := Handler(registry.New())
	for _, path := range []string{"/", "/api/parcels"} {
		got := call(h, "GET", path, "").Header()
		policy := got.Get("Content-Security-Policy")
		for _, want := range []string{"default-src 'none'", "connect-src 'self'", "base-uri 'none'", "form-action 'none'", "frame-ancestors 'none'"} {
			if !strings.Contains(policy, want) {
				t.Errorf("%s: the content security policy %q lacks %s", path, policy, want)
			}
		}
		if got.Get("X-Content-Type-Options") != "nosniff" {
			t.Errorf("%s: nosniff is missing", path)
		}
	}
}

// The reason for a failed write can hold a file path, which is nobody's
// business outside this machine's owner.
func TestInternalErrorsStayInternal(t *testing.T) {
	path := filepath.Join(t.TempDir(), "secret-name.jsonl")
	r, err := registry.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	r.Close()
	w := call(Handler(r), "POST", "/api/parcels", `{"by":"ann","owner":"Oak Farm","title":"D-1","shape":`+square(0, .001)+`}`)
	if want := `{"error":"the change could not be saved"}`; w.Code != 500 || strings.TrimSpace(w.Body.String()) != want {
		t.Errorf("got %d %s, want 500 %s", w.Code, w.Body, want)
	}
	if got := statusFor(fmt.Errorf("%w: why", registry.ErrReplay)); got != http.StatusUnprocessableEntity {
		t.Errorf("a request that could not be read back: status %d, want 422", got)
	}
}

func TestOtherSitesAreKeptOut(t *testing.T) {
	r := registry.New()
	h := Handler(r)
	body := `{"by":"eve","owner":"Eve","title":"D-1","shape":` + square(0, .001) + `}`
	for name, headers := range map[string][]string{
		"cross-site request":    {"Sec-Fetch-Site", "cross-site"},
		"foreign origin":        {"Origin", "https://evil.example"},
		"rebound name":          {"Host", "evil.example:8080"},
		"rebound, looks alike":  {"Host", "localhost.evil.example"},
		"rebound, same origin":  {"Host", "evil.example", "Sec-Fetch-Site", "same-origin"},
		"another local service": {"Origin", "http://localhost:9999"},
	} {
		if w := call(h, "POST", "/api/parcels", body, headers...); w.Code != http.StatusForbidden {
			t.Errorf("%s: got %d", name, w.Code)
		}
	}
	if w := call(h, "GET", "/api/journal", "", "Host", "evil.example"); w.Code != http.StatusForbidden {
		t.Errorf("reading through a rebound name: got %d", w.Code)
	}
	if len(r.Journal()) != 0 {
		t.Error("a request from another site changed the registry")
	}
	for _, host := range []string{"localhost:8080", "127.0.0.1:8080", "[::1]:8080", "localhost"} {
		if w := call(h, "GET", "/api/parcels", "", "Host", host); w.Code != 200 {
			t.Errorf("%s: got %d", host, w.Code)
		}
	}
}
