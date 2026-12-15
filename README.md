# Egulu Cloud Go SDK (`egulu.cloud/sdk/go`)

Go client for the Egulu Cloud HTTP API (`/v1`), generated from OpenAPI 3.1 with zero external module dependencies.

## Install from a checkout

This SDK uses the module path `egulu.cloud/sdk/go`. From your application's Go module, clone the SDK alongside the application and point Go to the checkout.

```sh
git clone --branch v0.1.0 https://github.com/Egulu-Cloud/sdk-go.git ../egulu-sdk-go
go mod edit -replace=egulu.cloud/sdk/go=../egulu-sdk-go
go get egulu.cloud/sdk/go@v0.1.0
```

Run `go test ./...` in the SDK directory to run the Go tests.

## Quickstart

```go
package main

import (
	"context"
	"fmt"
	"log"

	sdk "egulu.cloud/sdk/go"
)

func main() {
	client := sdk.NewClient(
		sdk.WithBaseURL("https://api.egulu.cloud"),
		sdk.WithCredential(sdk.NewDefaultEguluCredential()),
	)
	locations, err := client.Execute(context.Background(), "Locations_list", nil, nil)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(locations)
}
```

## Licence

Licensed under the Apache License, Version 2.0 (`Apache-2.0`). See `LICENSE`.

## Downloads and support

[Version 0.1.0](https://github.com/Egulu-Cloud/sdk-go/releases/tag/v0.1.0) includes SHA-256 checksums and a software bill of materials. Download the assets and SHA256SUMS into one directory and run `sha256sum -c SHA256SUMS` on Linux to check the files.

[Developer guide](https://egulu.cloud/developers) · [API reference](https://docs.egulu.cloud/api/) · [Report a problem](https://github.com/Egulu-Cloud/sdk-go/issues) · [Private support](https://egulu.cloud/contact)

Keep tokens, personal information and project data out of public issues.
