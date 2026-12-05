mock_provider "aws" {
  mock_data "aws_partition" {
    defaults = {
      partition = "aws"
    }
  }

  mock_data "aws_caller_identity" {
    defaults = {
      account_id = "123456789012"
      arn        = "arn:aws:iam::123456789012:user/terraform-test"
      user_id    = "AIDATEST"
    }
  }

  mock_resource "aws_iam_role" {
    defaults = {
      arn = "arn:aws:iam::123456789012:role/hako-test"
      id  = "hako-test"
    }
  }

  mock_resource "aws_cognito_resource_server" {
    defaults = {
      scope_identifiers = ["hako/api"]
    }
  }

  mock_resource "aws_lambda_function" {
    defaults = {
      arn = "arn:aws:lambda:ap-northeast-1:123456789012:function:hako-test"
    }
  }

  mock_resource "aws_cloudwatch_event_rule" {
    defaults = {
      arn = "arn:aws:events:ap-northeast-1:123456789012:rule/hako-test"
    }
  }

  mock_resource "aws_apigatewayv2_api" {
    defaults = {
      execution_arn = "arn:aws:execute-api:ap-northeast-1:123456789012:api-test"
    }
  }
}

run "dispatcher_can_publish_only_to_registered_preview_queue" {
  command = plan

  variables {
    aws_region                 = "ap-northeast-1"
    api_lambda_zip_path        = "variables.tf"
    dispatcher_lambda_zip_path = "variables.tf"
    enable_outbox_dispatcher   = true
    cognito_issuer_url         = "https://cognito-idp.ap-northeast-1.amazonaws.com/ap-northeast-1_Example123"
    cognito_user_pool_id       = "ap-northeast-1_Example123"
    resource_plane_manifest_json = jsonencode({
      schema_version = 1
      resource_planes = [{
        id                                = "rp-tokyo-01"
        provider                          = "aws"
        account_id                        = "123456789012"
        region                            = "ap-northeast-1"
        capabilities                      = ["microvm"]
        command_queue_url                 = "https://sqs.ap-northeast-1.amazonaws.com/123456789012/rp-tokyo-01-commands"
        result_queue_url                  = "https://sqs.ap-northeast-1.amazonaws.com/123456789012/rp-tokyo-01-results"
        preview_runtime_command_queue_url = "https://sqs.ap-northeast-1.amazonaws.com/123456789012/rp-tokyo-01-preview-commands"
      }]
    })
  }

  assert {
    condition = anytrue([
      for statement in jsondecode(aws_iam_role_policy.outbox_dispatcher.policy).Statement :
      statement.Sid == "PublishPreviewRuntimeCommandsToRegisteredPlanes" &&
      statement.Action == ["sqs:SendMessage"] &&
      statement.Resource == ["arn:aws:sqs:ap-northeast-1:123456789012:rp-tokyo-01-preview-commands"]
    ])
    error_message = "The Dispatcher role must receive SendMessage only for the Preview queue ARN registered to the Plane."
  }
}

run "dispatcher_rejects_preview_queue_from_another_plane_region" {
  command = plan

  variables {
    aws_region                 = "ap-northeast-1"
    api_lambda_zip_path        = "variables.tf"
    dispatcher_lambda_zip_path = "variables.tf"
    enable_outbox_dispatcher   = true
    cognito_issuer_url         = "https://cognito-idp.ap-northeast-1.amazonaws.com/ap-northeast-1_Example123"
    cognito_user_pool_id       = "ap-northeast-1_Example123"
    resource_plane_manifest_json = jsonencode({
      schema_version = 1
      resource_planes = [{
        id                                = "rp-tokyo-01"
        provider                          = "aws"
        account_id                        = "123456789012"
        region                            = "ap-northeast-1"
        capabilities                      = ["microvm"]
        command_queue_url                 = "https://sqs.ap-northeast-1.amazonaws.com/123456789012/rp-tokyo-01-commands"
        result_queue_url                  = "https://sqs.ap-northeast-1.amazonaws.com/123456789012/rp-tokyo-01-results"
        preview_runtime_command_queue_url = "https://sqs.us-east-1.amazonaws.com/999999999999/foreign-preview-commands"
      }]
    })
  }

  expect_failures = [var.resource_plane_manifest_json]
}

run "coding_agent_run_creation_remains_default_off" {
  command = plan

  variables {
    aws_region           = "ap-northeast-1"
    api_lambda_zip_path  = "variables.tf"
    cognito_issuer_url   = "https://cognito-idp.ap-northeast-1.amazonaws.com/ap-northeast-1_Example123"
    cognito_user_pool_id = "ap-northeast-1_Example123"
  }

  assert {
    condition     = aws_lambda_function.api.environment[0].variables["HAKO_CODING_AGENT_RUNS_ENABLED"] == "false"
    error_message = "Coding Agent capability exposure must remain disabled by default."
  }

  assert {
    condition     = aws_lambda_function.api.environment[0].variables["HAKO_RESOURCE_PLANE_ARTIFACT_GATEWAY_ORIGINS"] == "{}"
    error_message = "Browser artifact delivery must remain disabled until trusted per-Plane HTTPS origins are configured."
  }

  assert {
    condition     = aws_lambda_function.api.environment[0].variables["HAKO_RESOURCE_PLANE_WORKSPACE_SESSION_SECRET_ARNS"] == "{}"
    error_message = "Resource Plane Workspace Session credentials must remain disabled by default."
  }
}

run "artifact_gateway_origin_is_mapped_by_resource_plane" {
  command = plan

  variables {
    aws_region           = "ap-northeast-1"
    api_lambda_zip_path  = "variables.tf"
    cognito_issuer_url   = "https://cognito-idp.ap-northeast-1.amazonaws.com/ap-northeast-1_Example123"
    cognito_user_pool_id = "ap-northeast-1_Example123"
    resource_plane_artifact_gateway_origins = {
      rp-test = "https://artifacts-rp-test.example.test"
    }
    resource_plane_workspace_session_secret_arns = {
      "rp-test" = "arn:aws:secretsmanager:ap-northeast-1:123456789012:secret:hako/rp-test/workspace-session"
    }
  }

  assert {
    condition     = aws_lambda_function.api.environment[0].variables["HAKO_RESOURCE_PLANE_ARTIFACT_GATEWAY_ORIGINS"] == jsonencode({ "rp-test" = "https://artifacts-rp-test.example.test" })
    error_message = "The API must receive the exact configured Gateway origin associated with its Resource Plane."
  }

  assert {
    condition     = aws_lambda_function.api.environment[0].variables["HAKO_RESOURCE_PLANE_WORKSPACE_SESSION_SECRET_ARNS"] == jsonencode({ "rp-test" = "arn:aws:secretsmanager:ap-northeast-1:123456789012:secret:hako/rp-test/workspace-session" }) && strcontains(aws_iam_role_policy.api_lambda.policy, "arn:aws:secretsmanager:ap-northeast-1:123456789012:secret:hako/rp-test/workspace-session")
    error_message = "The API must read only the explicitly configured per-Plane Workspace Session Secret."
  }
}

run "coding_agent_run_creation_requires_workload_run_creation" {
  command = plan

  variables {
    aws_region                       = "ap-northeast-1"
    api_lambda_zip_path              = "variables.tf"
    cognito_issuer_url               = "https://cognito-idp.ap-northeast-1.amazonaws.com/ap-northeast-1_Example123"
    cognito_user_pool_id             = "ap-northeast-1_Example123"
    enable_coding_agent_run_creation = true
  }

  expect_failures = [var.enable_coding_agent_run_creation]
}

run "subprocess_routes_and_storage_are_scoped" {
  command = plan

  variables {
    aws_region           = "ap-northeast-1"
    api_lambda_zip_path  = "variables.tf"
    cognito_issuer_url   = "https://cognito-idp.ap-northeast-1.amazonaws.com/ap-northeast-1_Example123"
    cognito_user_pool_id = "ap-northeast-1_Example123"
    subprocess_storage = {
      bucket_arn = "arn:aws:s3:::hako-subprocess-test"
      prefix     = "state/rp-test"
      secret_arns = {
        rp-test = "arn:aws:secretsmanager:ap-northeast-1:123456789012:secret:hako/subprocess-test"
      }
    }
  }

  assert {
    condition = (
      aws_apigatewayv2_route.resource_plane_subprocess["handoffs"].authorization_type == "NONE" &&
      aws_apigatewayv2_route.resource_plane_subprocess["resumes"].route_key == "POST /v1/internal/resource-planes/{resource_plane_id}/workload-subprocess-resumes"
    )
    error_message = "Subprocess handoff and resume requests must reach the API's HMAC authentication."
  }

  assert {
    condition = anytrue([
      for statement in jsondecode(aws_iam_role_policy.api_lambda.policy).Statement :
      statement.Sid == "ReadSubprocessState" && statement.Action == ["s3:GetObject"] &&
      statement.Resource == ["arn:aws:s3:::hako-subprocess-test/state/rp-test/*"]
    ])
    error_message = "The API may read Subprocess objects only under the configured prefix."
  }
}
