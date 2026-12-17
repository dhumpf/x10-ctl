package cloud

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestExtraRoutesServed(t *testing.T) {
	old := extraRoutes
	defer func() { extraRoutes = old }()
	extraRoutes = append(extraRoutes, func(a *CloudAPI, mux *http.ServeMux) {
		mux.HandleFunc("/extra/path", func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusTeapot)
		})
	})
	w := httptest.NewRecorder()
	NewCloudAPI(t.TempDir(), "127.0.0.1", 8883, "").handler().ServeHTTP(w,
		httptest.NewRequest(http.MethodPost, "/extra/path", nil))
	if w.Code != http.StatusTeapot {
		t.Fatalf("extra route not served: %d", w.Code)
	}
}
