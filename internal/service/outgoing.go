package service

import "net/http"

// direct sends the requests that no AWS package makes. It doesn't follow redirects, so alerts reach
// only AWS and the address that the user entered.
var direct = http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
