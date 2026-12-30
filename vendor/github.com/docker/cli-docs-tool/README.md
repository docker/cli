[![PkgGoDev](https://img.shields.io/badge/go.dev-docs-007d9c?logo=go&logoColor=white&style=flat-square)](https://pkg.go.dev/github.com/docker/cli-docs-tool)
[![Test Status](https://img.shields.io/github/actions/workflow/status/docker/cli-docs-tool/test.yml?branch=main&label=test&logo=github&style=flat-square)](https://github.com/docker/cli-docs-tool/actions?query=workflow%3Atest)
[![Go Report Card](https://goreportcard.com/badge/github.com/docker/cli-docs-tool)](https://goreportcard.com/report/github.com/docker/cli-docs-tool)

## About

This is a library containing utilities to generate (reference) documentation
for the [`docker` CLI](https://github.com/docker/cli) on [docs.docker.com](https://docs.docker.com/reference/).

## Disclaimer

This library is intended for use by Docker's CLIs, and is not intended to be a
general-purpose utility. Various bits are hard-coded or make assumptions that
are very specific to our use-case. Contributions are welcome, but we will not
accept contributions to make this a general-purpose module.

## Usage

To generate documentation for your CLI, we recommend using a separate Go
module in your repository to keep documentation dependencies separate
from your CLI's dependencies.

For example, to create a Go module in a `docs` directory:

```console
$ mkdir docs
$ cd docs
$ go mod init github.com/example/mycli/docs
$ go get github.com/docker/cli-docs-tool
```

Next, create a file named `main.go` inside that directory:

```go
package main

import (
	"log"

	"github.com/docker/cli-docs-tool"
	"github.com/example/mycli/commands"
)

func main() {
	client, err := clidocstool.New(clidocstool.Options{
		Root:      commands.NewRootCommand(),
		SourceDir: "reference",
	})
	if err != nil {
		log.Fatal(err)
	}
	if err := client.GenAllTree(); err != nil {
		log.Fatal(err)
	}
}
```

Replace `commands.NewRootCommand()` with the function that constructs
your CLI's Cobra command tree.

Run the generator to generate Markdown, YAML, and man pages:

```console
$ go mod tidy
$ go run .
```

Generated documentation will be available in `./reference`.

The Markdown generator updates the content between the
`<!---MARKER_GEN_START-->` and `<!---MARKER_GEN_END-->` markers,
preserving handwritten content outside those markers.

The YAML and man page generators use the `## Description` and
`## Examples` sections of the Markdown files to populate command
descriptions and examples.

See the [example](example/) for a complete example that generates
documentation for a Docker CLI plugin and writes different documentation
formats to separate directories.

## Contributing

Want to contribute? Awesome! You can find information about contributing to
this project in the [CONTRIBUTING.md](/.github/CONTRIBUTING.md)
