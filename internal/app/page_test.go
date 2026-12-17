package app

import (
	"strings"
	"testing"
)

// The page is assembled from web/. A marker left in place ships a page with
// no styles or no script, which still loads and looks broken.
func TestPageAssembled(t *testing.T) {
	for _, m := range []string{"__CSS__", "__JS__"} {
		if strings.Contains(pageHTML, m) {
			t.Errorf("marker %s left in the page", m)
		}
	}
	if !strings.Contains(pageHTML, "<style>\n  :root{") {
		t.Error("style.css not inside <style>")
	}
	if !strings.Contains(pageHTML, "</main><script>\nconst PAGES=") {
		t.Error("app.js not inside <script>")
	}
	if !strings.HasSuffix(pageHTML, "</script></body></html>") {
		t.Error("page does not end with the closing tags")
	}
}
