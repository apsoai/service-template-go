@issue-5
Feature: Agent guidance files in the Go service template
  As a developer whose coding agent works in a repo generated from this template
  I want AGENTS.md, CLAUDE.md and Copilot instructions at the repo root
  So that the agent edits .apsorc and extensions/ and never hand-writes generated code

  @api @smoke @positive
  Scenario: [5.1] The template ships the three guidance files
    Given the template repository at its root
    Then the file "AGENTS.md" exists
    And the file "CLAUDE.md" exists
    And the file ".github/copilot-instructions.md" exists

  @api @critical @positive
  Scenario: [5.2] CLAUDE.md and the Copilot instructions point to AGENTS.md
    Given the template repository at its root
    Then "CLAUDE.md" contains "AGENTS.md"
    And ".github/copilot-instructions.md" contains "AGENTS.md"
    And "CLAUDE.md" has at most 30 lines

  @api @critical @positive
  Scenario: [5.3] AGENTS.md names only paths that exist in this template
    Given the template repository at its root
    Then every path in the fenced block under "## Layout" in "AGENTS.md" exists as a tracked file or directory
    And ".apsorc" has "rootFolder" "." and "autogenFolder" "autogen"

  @api @critical @negative
  Scenario: [5.4] No guidance file names a CLI flag that does not exist
    Given the template repository at its root
    Then no guidance file contains "apso migrate --apply"
    And "AGENTS.md" contains "make migrate-up"
    And "Makefile" defines the target "migrate-up"

  @api @critical @negative
  Scenario: [5.5] No guidance file says autogen is deleted on generate
    Given the template repository at its root
    Then no guidance file contains "deleted and rewritten" after collapsing whitespace
    And "AGENTS.md" contains "overwritten"
    And "CLAUDE.md" contains "overwritten"

  @api @regression @negative
  Scenario: [5.6] No guidance file links to the dead rules URL
    Given the template repository at its root
    Then no guidance file contains "docs.apso.ai/rules"
    And "AGENTS.md" contains "https://docs.apso.ai/agents/rules"
    And "CLAUDE.md" contains "https://docs.apso.ai/agents/rules"
    And ".github/copilot-instructions.md" contains "https://docs.apso.ai/agents/rules"

  @api @regression @edge-case
  Scenario: [5.7] The guidance files contain no em dash
    Given the template repository at its root
    Then no guidance file contains the character "—"

  @api @regression @edge-case
  Scenario: [5.8] The template does not track a Cursor rules copy
    Given the template repository at its root
    Then "git ls-files .cursor" prints nothing

  @api @critical @positive
  Scenario: [5.9] The scopeBy rule states the real Go status
    Given the template repository at its root
    Then "AGENTS.md" contains "scopeBy"
    And "AGENTS.md" contains "apsoai/cli#153"
    And "AGENTS.md" does not contain "enforced structurally"

  @api @regression @positive
  Scenario: [5.10] AGENTS.md links the .apsorc reference and the full MCP tool list
    Given the template repository at its root
    Then "AGENTS.md" contains "https://docs.apso.ai/reference/apsorc"
    And "AGENTS.md" contains each of "design_schema", "validate_schema", "scaffold_api", "setup_auth", "start_dev_server", "deploy_api", "diagnose", "report_issue" and "apso://current-schema"
