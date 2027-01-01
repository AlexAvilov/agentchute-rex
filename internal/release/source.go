package release

import "net/http"

// transport is how this program reaches GitHub: Go's own, which checks every secure
// connection and honours HTTPS_PROXY. It is alone in this file because test builds of the
// whole program replace the file, so that the program itself needs no switch for tests.
func transport() http.RoundTripper { return http.DefaultTransport.(*http.Transport).Clone() }
