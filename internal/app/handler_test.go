package app

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// The replies are part of the page contract. postJSON and replyErr have to
// write exactly what the inline checks they replaced wrote.
func TestPostJSONRejectsGet(t *testing.T) {
	w := httptest.NewRecorder()
	var v struct{ A int }
	if postJSON(w, httptest.NewRequest(http.MethodGet, "/x", nil), &v) {
		t.Fatal("GET accepted")
	}
	if w.Code != http.StatusMethodNotAllowed || strings.TrimSpace(w.Body.String()) != `{"error":"POST only"}` {
		t.Fatalf("got %d %s", w.Code, w.Body)
	}
}

func TestPostJSONRejectsBadJSON(t *testing.T) {
	w := httptest.NewRecorder()
	var v struct{ A int }
	if postJSON(w, httptest.NewRequest(http.MethodPost, "/x", strings.NewReader("{")), &v) {
		t.Fatal("bad json accepted")
	}
	if w.Code != http.StatusBadRequest || strings.TrimSpace(w.Body.String()) != `{"error":"bad json","ok":false}` {
		t.Fatalf("got %d %s", w.Code, w.Body)
	}
}

func TestPostJSONDecodes(t *testing.T) {
	w := httptest.NewRecorder()
	var v struct{ A int }
	if !postJSON(w, httptest.NewRequest(http.MethodPost, "/x", strings.NewReader(`{"A":7}`)), &v) || v.A != 7 {
		t.Fatalf("want A=7, got %+v, reply %s", v, w.Body)
	}
	if w.Body.Len() != 0 {
		t.Fatalf("wrote a reply on success: %s", w.Body)
	}
}

func TestReplyErr(t *testing.T) {
	w := httptest.NewRecorder()
	replyErr(w, http.StatusOK, errors.New("mds_pub down"))
	if w.Code != http.StatusOK || strings.TrimSpace(w.Body.String()) != `{"error":"mds_pub down","ok":false}` {
		t.Fatalf("got %d %s", w.Code, w.Body)
	}
}
