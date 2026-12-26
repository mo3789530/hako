.PHONY: terraform-fmt terraform-validate terraform-test

TERRAFORM ?= terraform

terraform-fmt:
	$(TERRAFORM) fmt -check -recursive infra/terraform

terraform-validate:
	@set -e; \
	for root in infra/terraform/environments/dev/control-plane infra/terraform/environments/dev/resource-plane; do \
		$(TERRAFORM) -chdir=$$root init -backend=false -input=false; \
		$(TERRAFORM) -chdir=$$root validate; \
	done

terraform-test:
	$(TERRAFORM) -chdir=infra/terraform/modules/control-plane init -backend=false -input=false
	$(TERRAFORM) -chdir=infra/terraform/modules/control-plane test
	$(TERRAFORM) -chdir=infra/terraform/modules/resource-plane init -backend=false -input=false
	$(TERRAFORM) -chdir=infra/terraform/modules/resource-plane test
	$(TERRAFORM) -chdir=infra/terraform/modules/workspace-storage init -backend=false -input=false
	$(TERRAFORM) -chdir=infra/terraform/modules/workspace-storage test
	$(TERRAFORM) -chdir=infra/terraform/modules/github-broker-tenant-iam init -backend=false -input=false
	$(TERRAFORM) -chdir=infra/terraform/modules/github-broker-tenant-iam test
	$(TERRAFORM) -chdir=infra/terraform/modules/tenant-model-credential-reader-role init -backend=false -input=false
	$(TERRAFORM) -chdir=infra/terraform/modules/tenant-model-credential-reader-role test
