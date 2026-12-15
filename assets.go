package sleeklocal

import _ "embed"

//go:embed runtimes.json
var EmbeddedRuntimesJSON []byte

//go:embed runtimes.json.minisig
var EmbeddedRuntimesSig []byte
