.DEFAULT_GOAL := help
PYTHON ?= $(if $(wildcard coding-agent/.venv/bin/python),$(abspath coding-agent/.venv/bin/python),python3)

include make/help.mk
include make/local-workspace.mk
include make/development.mk
include make/aws.mk
include make/images.mk
include make/terraform.mk
