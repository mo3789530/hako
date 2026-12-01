# AWS Emulator integration tests

Hako has an opt-in integration target for AWS SDK adapters. It builds the
official AWS Emulator Linux package into a temporary container, binds its HTTPS
endpoint to loopback, and removes the container and its generated credentials
when the test finishes.

```sh
make test-aws-emulator
```

Docker or Podman is required. The test runner pins AWS Emulator to `1.0.823.1`
by default. To try a different published version, set `AWS_EMULATOR_VERSION`;
upgrade the default only after validating the suite against that version. The
version in `versions.json` includes the RPM release as its fourth component,
which the runner converts to the package's version-release filename.

The tagged tests exercise the production Go adapters for:

- S3 checkpoint save, restore, checksum validation, and deletion;
- immutable Subprocess snapshot conditional save, identical retry,
  revision-bound load, and deletion;
- SQS Workload result publication and receive;
- Secrets Manager create/read/delete.

The runner gives the tests only the emulator-generated shared credentials and
CA bundle, removes ambient AWS credential sources, and uses an explicit local
endpoint. Before any service test, the suite calls STS and requires account
`000000000000` and the emulator identity. A wrong or missing endpoint or
credential set fails closed.

These tests check SDK/API integration, not AWS security or runtime fidelity.
They do not validate IAM/bucket/KMS policies, cross-account behavior, Aurora
DSQL semantics, Cognito production configuration, Lambda MicroVM isolation, or
AgentCore execution. Keep the existing mock, PostgreSQL, Lambda Runtime
Interface Emulator, and approved real-AWS acceptance tests for those boundaries.
The emulator keeps resources in memory and the runner does not persist them.

AWS Emulator is a separate product from the Lambda Runtime Interface Emulator
used by `make test-api-lambda-rie-smoke`. The latter validates the Lambda
Runtime API and does not provide AWS service APIs.
