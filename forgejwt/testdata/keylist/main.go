// Command keylist renders the issuer's discovery document and key list
// from a signing key file: the local equivalent of the hive's
// `forge key-list`, used by forgejo-live.sh. It lives under testdata so it
// is not part of any package the module builds; run it with
// `go run ./forgejwt/testdata/keylist`.
package main

import (
	"flag"
	"fmt"
	"log"
	"os"
	"path/filepath"

	"github.com/hivecommons/crux/forgejwt"
)

func main() {
	issuer := flag.String("issuer", "", "https origin the key list is published at (required)")
	key := flag.String("key", "", "signing key file whose public half is listed (required)")
	out := flag.String("out", "", "directory the two documents are written to (required)")
	flag.Parse()
	if *issuer == "" || *key == "" || *out == "" {
		flag.Usage()
		os.Exit(2)
	}
	iss, err := forgejwt.ParseIssuer(*issuer)
	if err != nil {
		log.Fatal(err)
	}
	discovery, jwks, skipped, err := forgejwt.KeyListFromFiles(iss, *key, nil)
	for _, err := range skipped {
		fmt.Fprintf(os.Stderr, "keylist: %v\n", err)
	}
	if err != nil {
		log.Fatal(err)
	}
	write := func(rel string, doc []byte) {
		path := filepath.Join(*out, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil { // #nosec G301 -- testdata output dir; the fixtures written below are public discovery/JWKS JSON
			log.Fatal(err)
		}
		if err := os.WriteFile(path, doc, 0o644); err != nil { // #nosec G306 -- public discovery/JWKS test fixtures, not secrets
			log.Fatal(err)
		}
	}
	write(forgejwt.DiscoveryPath, discovery)
	write(forgejwt.KeyListPath, jwks)
}
