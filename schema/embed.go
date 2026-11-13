// Package schema embeds the committed RouterOS schemas (format in README.org) so the provider
// can build its resources from them at run time.
package schema

import _ "embed"

// RouterOS725 is routeros-7.25.json.
//
//go:embed routeros-7.25.json
var RouterOS725 []byte
