# Contributing

```shell
make            # format, lint, test and generate the docs
make install    # install the provider in $(go env GOPATH)/bin
```

`make test` needs no account: it runs Terraform against an in-memory API (`internal/provider/fake_api_test.go`), which checks every request and response against `testdata/contract.json`. That file holds the schemas of the operations the provider uses, taken from the [OpenAPI document](https://guaracloud.com/openapi.json).

`make testacc` creates and destroys real resources in the account of `GUARA_API_KEY`, which may cost money.

To try a local build, run `make install` and add this to `~/.terraformrc`, with your own path. Then skip `terraform init`.

```hcl
provider_installation {
  dev_overrides {
    "vicotrbb/guaracloud" = "/home/you/go/bin"
  }
  direct {}
}
```

The files in `docs/` are generated from the schemas and `examples/`: change those and run `make generate`.

## Releasing

1. Move the changes in `CHANGELOG.md` under the new version.
2. Push a tag such as `v0.1.0`. The release workflow builds, signs and publishes the files, and the Terraform Registry picks them up.

The workflow needs the repository secrets `GPG_PRIVATE_KEY` and `PASSPHRASE`. The public key must be registered in the Terraform Registry.
