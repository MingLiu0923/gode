// Build from the repository root with scripts/package-properties-plugin.sh.
package main

import (
	"context"
	"log"
	"os"

	"gode/examples/plugins/properties"
	"gode/pkg/godeplugin"
)

func main() {
	server := godeplugin.NewServer(os.Stdout, godeplugin.BaseHandler{})
	if err := server.RegisterEditor("properties", properties.Provider{}); err != nil {
		log.Fatal(err)
	}
	if err := server.Serve(context.Background(), os.Stdin); err != nil {
		log.Fatal(err)
	}
}
