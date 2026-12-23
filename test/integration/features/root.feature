@root
Feature: /

  Scenario: GET /
    Given I have a default Gotenberg container
    When I make a "GET" request to Gotenberg at the "/" endpoint
    Then the response status code should be 200
    Then the response header "Content-Type" should be "text/html; charset=UTF-8"
    Then the response body should match string:
      """
      Hey, Gotenberg has no UI, it's an API. Head to the <a href="https://gotenberg.dev">documentation</a> to learn how to interact with it 🚀
      """

  Scenario: GET / (Gotenberg Trace)
    Given I have a Gotenberg container with the following environment variable(s):
      | API_ENABLE_SYSTEM_ROUTES_TELEMETRY | true |
    When I make a "GET" request to Gotenberg at the "/" endpoint with the following header(s):
      | Gotenberg-Trace | root |
    Then the response status code should be 200
    Then the response header "Gotenberg-Trace" should be "root"
    Then the Gotenberg container should log the following entries:
      | "correlation_id":"root" |

  # Every answer carries both headers, the system routes and the errors
  # included, even though the root route logs and traces nothing by default.
  Scenario: GET / (Headers)
    Given I have a default Gotenberg container
    When I make a "GET" request to Gotenberg at the "/" endpoint with the following header(s):
      | Gotenberg-Trace | root-headers |
    Then the response status code should be 200
    Then the response header "Gotenberg-Trace" should be "root-headers"
    Then the response header "Gotenberg-Version" should be "{version}"

  Scenario: GET /nope (Not Found)
    Given I have a default Gotenberg container
    When I make a "GET" request to Gotenberg at the "/nope" endpoint with the following header(s):
      | Gotenberg-Trace | not-found |
    Then the response status code should be 404
    Then the response header "Gotenberg-Trace" should be "not-found"
    Then the response header "Gotenberg-Version" should be "{version}"
    Then the response body should match string:
      """
      The route '/nope' does not exist. Check the path, and that this image includes the module that serves it
      """

  Scenario: GET / (Basic Auth)
    Given I have a Gotenberg container with the following environment variable(s):
      | API_ENABLE_BASIC_AUTH             | true |
      | GOTENBERG_API_BASIC_AUTH_USERNAME | foo  |
      | GOTENBERG_API_BASIC_AUTH_PASSWORD | bar  |
    When I make a "GET" request to Gotenberg at the "/" endpoint
    Then the response status code should be 401

  # A request without a Bearer token is rejected. The JWKS URL is never fetched
  # here, so no OIDC provider needs to be reachable.
  Scenario: GET / (OIDC Auth)
    Given I have a Gotenberg container with the following environment variable(s):
      | API_ENABLE_OIDC_AUTH | true                             |
      | API_OIDC_ISSUER      | https://gotenberg.test/          |
      | API_OIDC_AUDIENCE    | gotenberg                        |
      | API_OIDC_JWKS_URL    | https://gotenberg.test/jwks.json |
    When I make a "GET" request to Gotenberg at the "/" endpoint
    Then the response status code should be 401

  Scenario: GET /foo/ (Root Path)
    Given I have a Gotenberg container with the following environment variable(s):
      | API_ROOT_PATH | /foo/ |
    When I make a "GET" request to Gotenberg at the "/foo/" endpoint
    Then the response status code should be 200

  Scenario: GET /favicon.ico
    Given I have a default Gotenberg container
    When I make a "GET" request to Gotenberg at the "/favicon.ico" endpoint
    Then the response status code should be 204

  Scenario: GET /favicon.ico (Gotenberg Trace)
    Given I have a default Gotenberg container
    When I make a "GET" request to Gotenberg at the "/favicon.ico" endpoint with the following header(s):
      | Gotenberg-Trace | favicon |
    Then the response status code should be 204
    Then the response header "Gotenberg-Trace" should be "favicon"
    Then the Gotenberg container should log the following entries:
      | "correlation_id":"favicon" |

  Scenario: GET /favicon.ico (Basic Auth)
    Given I have a Gotenberg container with the following environment variable(s):
      | API_ENABLE_BASIC_AUTH             | true |
      | GOTENBERG_API_BASIC_AUTH_USERNAME | foo  |
      | GOTENBERG_API_BASIC_AUTH_PASSWORD | bar  |
    When I make a "GET" request to Gotenberg at the "/favicon.ico" endpoint
    Then the response status code should be 401

  Scenario: GET /foo/favicon.ico (Root Path)
    Given I have a Gotenberg container with the following environment variable(s):
      | API_ROOT_PATH | /foo/ |
    When I make a "GET" request to Gotenberg at the "/foo/favicon.ico" endpoint
    Then the response status code should be 204
