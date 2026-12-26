# Command packages

- `control-plane/`: Hako CLI, API, dispatcher, reconciler, migration, and result consumer.
- `aws/`: AWS Lambda entrypoints.
- `local/`: local identity provider, Workspace workers and setup tools, and the fake Resource Plane controller.
- `guest/`: processes packaged into VM guest images.
- `services/`: long-running Gateway, credential broker, and checks consumer services.
- `tools/`: key validation and AWS or Workspace operator commands.

Build output names stay stable. Build commands and scripts refer to the package paths in these groups.
