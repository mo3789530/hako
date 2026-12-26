.PHONY: help

help:
	@printf 'Usage: make <target>\n'
	@for file in $(filter make/%.mk,$(MAKEFILE_LIST)); do \
		[ "$$file" = make/help.mk ] && continue; \
		printf '\n%s:\n' "$${file##*/}"; \
		awk -F: '/^[[:alnum:]_.-]+:/ { target = $$1; if (target !~ /^\./ && target != "help" && !seen[target]++) printf "  make %s\n", target }' "$$file"; \
	done
