# Changelog

## 6.0.5 (2026-12-29)

### 🎯 Core

- 📦 **Dependencies**: Update `github.com/roadrunner-server/endure/v2` to `v2.7.3`, AWS SDK v2 (`aws-sdk-go-v2` `v1.51.3`, `config` `v1.34.4`, `credentials` `v1.22.4`, `service/sqs` `v1.55.4`, `github.com/aws/smithy-go` `v1.33.1`), and test dependencies.

## 6.0.4 (2026-12-23)

### 🎯 Core

- 📦 **Dependencies**: Update AWS SDK v2 (`aws-sdk-go-v2` `v1.51.2`, `config` `v1.34.3`, `credentials` `v1.22.3`, `service/sqs` `v1.55.3`, `github.com/aws/smithy-go` `v1.32.0`), `google.golang.org/genproto`, and test dependencies.

## 6.0.3 (2026-12-11)

### 🎯 Core

- 🐛 **OpenTelemetry trace headers**: Propagate SQS job trace headers case-insensitively with lowercase W3C and Jaeger keys on inject, guard injection with `IsRecording()`, and replace the SDK tracer fallback with `noop.NewTracerProvider()`. See [PR #926](https://github.com/roadrunner-server/sqs/pull/926) and [roadrunner#2491](https://github.com/roadrunner-server/roadrunner/issues/2491).
- 📦 **Dependencies**: Update AWS SDK v2 (`aws-sdk-go-v2` `v1.49.1`, `config` `v1.33.28`, `credentials` `v1.21.9`, `service/sqs` `v1.53.4`, `github.com/aws/smithy-go` `v1.29.0`), OpenTelemetry packages to `v1.48.0`, test dependencies, and the Go toolchain in `go.mod`, `tests/go.mod`, and `go.work` to `go1.27.5`.

## [6.0.2](https://github.com/roadrunner-server/sqs/compare/v6.0.1...v6.0.2) (2026-12-01)


### Bug Fixes

* **sqs:** replace invalid UTF-8 bytes in broker headers JSON ([#918](https://github.com/roadrunner-server/sqs/issues/918)) ([4076571](https://github.com/roadrunner-server/sqs/commit/4076571e8dd7398958fe2325314c53925caae478))

## 6.0.1 (2026-12-01)

### 🎯 Core

- ✨ **JSON v2**: Migrate JSON encoding and decoding to `encoding/json/v2`. The JSON encoder rejects invalid UTF-8 strings. See [PR #898](https://github.com/roadrunner-server/sqs/pull/898).
- 📦 **Dependencies**: Update `github.com/aws/aws-sdk-go-v2` to `v1.49.0`, `github.com/aws/aws-sdk-go-v2/config` to `v1.33.24`, `github.com/aws/aws-sdk-go-v2/credentials` to `v1.21.6`, `github.com/aws/aws-sdk-go-v2/service/sqs` to `v1.53.3`, `github.com/aws/smithy-go` to `v1.28.12`, `github.com/roadrunner-server/api-plugins/v6` to `v6.0.0`, `github.com/roadrunner-server/endure/v2` to `v2.7.2`, `github.com/roadrunner-server/errors` to `v1.6.0`, `github.com/roadrunner-server/goridge/v4` to `v4.0.1`, `github.com/roadrunner-server/jobs/v6` to `v6.1.2`, `github.com/roadrunner-server/pool/v2` to `v2.0.1`, `github.com/roadrunner-server/rpc/v6` to `v6.0.1`, and the Go toolchain in `go.mod`, `tests/go.mod`, and `go.work` to `go1.27.4`.
