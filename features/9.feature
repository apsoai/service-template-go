@issue-9
Feature: SQL statement text stays off database spans by default
  As an Apso service owner whose traces go to an Apso collector
  I want database spans to carry no SQL statement attribute unless I opt in
  So that SQL text with customer literals is not exported in traces

  Background:
    Given spans are exported through newTracerProvider, the provider builder InitTracing uses, into an in-memory exporter
    And GORM runs with the tracing plugin options cmd/main.go uses, in dry-run mode against the postgres dialector

  @api @critical @security
  Scenario: [9.1] A query span carries no statement text by default
    Given APSO_TRACE_SQL is unset
    When GORM runs a query on table "users" with the literal "alice@example.com"
    Then the exported span has no "db.query.text" attribute
    And no exported span attribute value contains "alice@example.com"

  @api @smoke @positive
  Scenario: [9.2] A query span keeps its name and timing by default
    Given APSO_TRACE_SQL is unset
    When GORM runs a query on table "users"
    Then the exported span is named "select users"
    And the exported span has "db.operation.name" "select"
    And the exported span has "db.collection.name" "users"
    And the exported span end time is not before its start time

  @api @critical @positive
  Scenario: [9.3] APSO_TRACE_SQL=true restores today's statement text
    Given APSO_TRACE_SQL is "true"
    When GORM runs a query on table "users" with the literal "alice@example.com"
    Then the exported span has a "db.query.text" attribute containing "alice@example.com"

  @api @regression @negative
  Scenario Outline: [9.4] A value that is not truthy keeps statement capture off
    Given APSO_TRACE_SQL is "<value>"
    When GORM runs a query on table "users" with the literal "alice@example.com"
    Then the exported span has no "db.query.text" attribute

    Examples:
      | value  |
      | false  |
      | 0      |
      |        |
      | random |

  @api @regression @edge-case
  Scenario: [9.5] The legacy "db.statement" attribute is stripped too
    Given APSO_TRACE_SQL is unset
    When a span with attribute "db.statement" "SELECT 1" and attribute "db.system.name" "postgresql" is exported
    Then the exported span has no "db.statement" attribute
    And the exported span has "db.system.name" "postgresql"

  @api @regression @edge-case
  Scenario Outline: [9.6] Every truthy value turns statement capture on
    Given APSO_TRACE_SQL is "<value>"
    When GORM runs a query on table "users" with the literal "alice@example.com"
    Then the exported span has a "db.query.text" attribute containing "alice@example.com"

    Examples:
      | value |
      | 1     |
      | yes   |
      | ON    |
      | true  |

  @api @regression @edge-case
  Scenario: [9.7] The redacting exporter forwards the batch without changing the original spans
    Given APSO_TRACE_SQL is unset
    And the inner exporter returns the error "collector down" from ExportSpans and from Shutdown
    When a batch of one span with "db.query.text" "SELECT 1" and one span with only "http.route" "/api/users" is exported
    Then the inner exporter receives 2 spans
    And the received span with "http.route" "/api/users" keeps that attribute
    And the original span still has "db.query.text" "SELECT 1"
    And ExportSpans returns the error "collector down"
    And Shutdown returns the error "collector down"

  @api @critical @security
  Scenario: [9.8] Database error text is stripped from a DB span's status and exception event
    Given APSO_TRACE_SQL is unset
    And a span with attribute "db.system.name" "postgresql" has error status and an exception event whose message contains "alice@example.com"
    And a span without database attributes has error status "boom" and the same exception event
    When both spans are exported
    Then the DB span keeps its error status code with an empty description
    And the DB span's exception event keeps "exception.type" and has no "exception.message"
    And the span without database attributes keeps its status description and exception message
    And the original DB span still has its status description and exception message
