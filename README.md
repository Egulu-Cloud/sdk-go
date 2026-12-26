<img src="./logo.png" width="104" alt="Egulu Cloud">

# Egulu Cloud SDK for Go

[![Release v0.1.0](docs/release.svg)](https://github.com/Egulu-Cloud/sdk-go/releases/tag/v0.1.0) [![Go · 1.27+](docs/runtime.svg)](#install) [![Apache License 2.0](docs/license.svg)](LICENSE)

Call the Egulu API from a Go service with a request deadline and no third-party module dependencies.

[**Install**](#install) &nbsp; · &nbsp; [First request](#list-locations-with-a-deadline) &nbsp; · &nbsp; [Documentation](https://egulu.cloud/developers) &nbsp; · &nbsp; [API reference](https://docs.egulu.cloud/api/) &nbsp; · &nbsp; [Issues](https://github.com/Egulu-Cloud/sdk-go/issues)

[![GO example — client.Execute(ctx, "Locations_list", nil, nil)](docs/example.png)](#list-locations-with-a-deadline)

## Install

Use Go 1.27 or later. The SDK declares the module path `egulu.cloud/sdk/go`. This example pins the release tag and resolves the module from a sibling checkout. Start in an empty directory.

```sh
go mod init example.com/locations
git clone --branch v0.1.0 --depth 1 https://github.com/Egulu-Cloud/sdk-go.git ../egulu-sdk-go
go mod edit -replace=egulu.cloud/sdk/go=../egulu-sdk-go
go get egulu.cloud/sdk/go@v0.1.0
```

For an existing project, skip `go mod init`. The replacement path is relative to `go.mod`. If your CI runner builds this project, check out the SDK at the same relative path.

## List locations with a deadline

Supply a short-lived Egulu access token through the `PLAT_ACCESS_TOKEN` environment variable in the process running the example. Keep the token out of source files and logs.

Save the following as `main.go`.

```go
package main

import (
	"context"
	"fmt"
	"log"
	"time"

	sdk "egulu.cloud/sdk/go"
)

func main() {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	client := sdk.NewClient(
		sdk.WithBaseURL("https://api.egulu.cloud"),
		sdk.WithCredential(sdk.NewDefaultEguluCredential()),
	)
	result, err := client.Execute(ctx, "Locations_list", nil, nil)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(result)
}
```

Run `go run .` to print the response from `GET /v1/locations`. The request has a 15-second deadline and creates no resources.

## Explore the module

- [Operation identifiers](operations.go) map names such as `Locations_list` to API requests.
- [Pagination](pagination.go) includes `Paginate` to stream results and `CollectAll` to gather a complete collection.
- [Credentials](credentials.go) describes how the SDK selects an access token.

To run the SDK tests from the example directory, use `(cd ../egulu-sdk-go && go test ./...)`.

## Releases and support

The [v0.1.0 release](https://github.com/Egulu-Cloud/sdk-go/releases/tag/v0.1.0) includes [SHA-256 checksums](SHA256SUMS) and software bills of materials in SPDX format. This project uses the [Apache License 2.0](LICENSE).

- [Report a client issue](https://github.com/Egulu-Cloud/sdk-go/issues) with your SDK version and Go toolchain version. Include a minimal example using sample data.
- For help with your account or project, email [support@egulu.cloud](mailto:support@egulu.cloud).
- Report vulnerabilities privately to [security@egulu.cloud](mailto:security@egulu.cloud). Keep tokens, personal information and project details out of public issues.

[Contributing](CONTRIBUTING.md) · [Code of conduct](CODE_OF_CONDUCT.md) · [Security](SECURITY.md) · [Egulu Cloud](https://egulu.cloud/)
