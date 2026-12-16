package app

// The web UI lives in web/ as plain files. They are assembled once into the
// single page handleIndex serves, so the page needs no extra requests.

import (
	_ "embed"
	"strings"
)

var (
	//go:embed web/index.html
	pageIndex string
	//go:embed web/style.css
	pageCSS string
	//go:embed web/app.js
	pageJS string
)

var pageHTML = assemblePage(pageIndex, pageCSS, pageJS)

func assemblePage(index, css, js string) string {
	page := strings.Replace(index, "__CSS__", css, 1)
	page = strings.Replace(page, "__JS__", js, 1)
	return strings.TrimSuffix(page, "\n")
}
