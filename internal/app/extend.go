package app

// Build extensions. A file added to this package can register one from init()
// to bring its own flags and listeners without touching Run. The public build
// registers none.

type extension struct {
	name  string
	flags func()                                // declare flags; runs before flag.Parse
	start func(s *server, stop <-chan struct{}) // runs once the server is built
}

var extensions []extension

func registerExtension(e extension) { extensions = append(extensions, e) }
