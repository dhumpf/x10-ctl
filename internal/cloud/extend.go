package cloud

import "net/http"

// extraRoutes lets a file added to this package serve more cloud API paths.
// The public build adds none. A path nobody serves gets the generic answer.
var extraRoutes []func(a *CloudAPI, mux *http.ServeMux)
