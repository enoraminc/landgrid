// Package web serves the registry as a small JSON API with a map page.
//
// It is a demonstration for one machine. It does not know who is calling: the
// name in "by" is taken as given.
package web

import (
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"

	"github.com/enoraminc/landgrid/geo"
	"github.com/enoraminc/landgrid/registry"
)

//go:embed index.html
var page []byte

const maxBody = 1 << 20

type request struct {
	By     string        `json:"by"`
	Owner  string        `json:"owner"`
	Title  string        `json:"title"`
	Reason string        `json:"reason"`
	Shape  geo.Polygon   `json:"shape"`
	Parts  []geo.Polygon `json:"parts"`
	IDs    []string      `json:"ids"`
}

// Handler serves the page at / and the API under /api.
func Handler(r *registry.Registry) http.Handler {
	mux := http.NewServeMux()
	read := func(pattern string, f func(id string) (any, error)) {
		mux.HandleFunc("GET "+pattern, func(w http.ResponseWriter, req *http.Request) {
			v, err := f(req.PathValue("id"))
			reply(w, http.StatusOK, v, err)
		})
	}
	write := func(pattern string, f func(id string, in request) (any, error)) {
		mux.HandleFunc("POST "+pattern, func(w http.ResponseWriter, req *http.Request) {
			in, err := decode(w, req)
			if err != nil {
				reply(w, 0, nil, err)
				return
			}
			v, err := f(req.PathValue("id"), in)
			reply(w, http.StatusCreated, v, err)
		})
	}

	read("/api/parcels", func(string) (any, error) { return r.Active(), nil })
	read("/api/parcels/{id}", func(id string) (any, error) { return r.Parcel(id) })
	read("/api/parcels/{id}/neighbours", func(id string) (any, error) { return r.Neighbours(id) })
	read("/api/parcels/{id}/history", func(id string) (any, error) { return r.History(id) })
	read("/api/transfers", func(string) (any, error) { return r.Transfers(), nil })
	read("/api/journal", func(string) (any, error) { return r.Journal(), nil })

	write("/api/parcels", func(_ string, in request) (any, error) {
		return r.Register(in.By, in.Owner, in.Title, in.Shape)
	})
	write("/api/parcels/{id}/subdivide", func(id string, in request) (any, error) {
		return r.Subdivide(in.By, id, in.Parts)
	})
	write("/api/merge", func(_ string, in request) (any, error) { return r.Merge(in.By, in.IDs, in.Title) })
	write("/api/parcels/{id}/transfer", func(id string, in request) (any, error) {
		return r.RequestTransfer(in.By, id, in.Owner, in.Title)
	})
	write("/api/transfers/{id}/approve", func(id string, in request) (any, error) { return r.Approve(in.By, id) })
	write("/api/transfers/{id}/reject", func(id string, in request) (any, error) {
		return r.Reject(in.By, id, in.Reason)
	})

	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write(page)
	})
	return guard(mux)
}

// guard keeps other web sites out. The server listens on this machine only,
// but any page open in the same browser can still send requests to it.
func guard(next http.Handler) http.Handler {
	next = http.NewCrossOriginProtection().Handler(next)
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; "+
			"connect-src 'self'; img-src data:; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Cache-Control", "no-store")
		// A hostile domain name can be pointed at 127.0.0.1. Its name then
		// shows up here.
		if !local(req.Host) {
			reply(w, http.StatusForbidden, map[string]string{"error": "this server answers only to localhost"}, nil)
			return
		}
		next.ServeHTTP(w, req)
	})
}

func local(host string) bool {
	if name, _, err := net.SplitHostPort(host); err == nil {
		host = name
	}
	return host == "localhost" || host == "127.0.0.1" || host == "::1" || host == "[::1]"
}

var errBody = errors.New("the request body is not usable")

func decode(w http.ResponseWriter, req *http.Request) (in request, err error) {
	d := json.NewDecoder(http.MaxBytesReader(w, req.Body, maxBody))
	d.DisallowUnknownFields()
	if err := d.Decode(&in); err != nil {
		return in, fmt.Errorf("%w: %w", errBody, err)
	}
	if _, err := d.Token(); err != io.EOF {
		return in, fmt.Errorf("%w: there is something after the JSON value", errBody)
	}
	return in, nil
}

func reply(w http.ResponseWriter, status int, v any, err error) {
	if err != nil {
		status = statusFor(err)
		v = map[string]string{"error": err.Error()}
		if status == http.StatusInternalServerError {
			v = map[string]string{"error": "the change could not be saved"} // the cause may name a file path
		}
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func statusFor(err error) int {
	is := func(targets ...error) bool {
		for _, t := range targets {
			if errors.Is(err, t) {
				return true
			}
		}
		return false
	}
	var tooBig *http.MaxBytesError
	switch {
	case errors.As(err, &tooBig):
		return http.StatusRequestEntityTooLarge
	case is(registry.ErrNotFound):
		return http.StatusNotFound
	case is(registry.ErrSamePerson):
		return http.StatusForbidden
	case is(registry.ErrOverlap, registry.ErrNotActive, registry.ErrPending, registry.ErrDecided, registry.ErrOwners):
		return http.StatusConflict
	case is(geo.ErrGap, geo.ErrOutside, geo.ErrPartsOverlap, geo.ErrNotOnePiece, registry.ErrReplay):
		return http.StatusUnprocessableEntity
	case is(errBody, geo.ErrInvalid, registry.ErrInput):
		return http.StatusBadRequest
	}
	return http.StatusInternalServerError
}
