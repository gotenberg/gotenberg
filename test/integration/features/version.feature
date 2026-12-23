@version
Feature: /version

  Scenario: GET /version
    Given I have a default Gotenberg container
    When I make a "GET" request to Gotenberg at the "/version" endpoint
    Then the response status code should be 200
    Then the response header "Content-Type" should be "text/plain; charset=UTF-8"
    Then the response header "Gotenberg-Version" should be "{version}"
    Then the response body should match string:
      """
      {version}
      """

  Scenario: GET /version (Gotenberg Trace)
    Given I have a Gotenberg container with the following environment variable(s):
      | API_ENABLE_SYSTEM_ROUTES_TELEMETRY | true |
    When I make a "GET" request to Gotenberg at the "/version" endpoint with the following header(s):
      | Gotenberg-Trace | version |
    Then the response status code should be 200
    Then the response header "Gotenberg-Trace" should be "version"
    Then the Gotenberg container should log the following entries:
      | "correlation_id":"version" |

  Scenario: GET /version (Gotenberg Trace Header)
    Given I have a default Gotenberg container
    When I make a "GET" request to Gotenberg at the "/version" endpoint with the following header(s):
      | Gotenberg-Trace | version-headers |
    Then the response status code should be 200
    Then the response header "Gotenberg-Trace" should be "version-headers"

  Scenario: GET /version (Basic Auth)
    Given I have a Gotenberg container with the following environment variable(s):
      | API_ENABLE_BASIC_AUTH             | true |
      | GOTENBERG_API_BASIC_AUTH_USERNAME | foo  |
      | GOTENBERG_API_BASIC_AUTH_PASSWORD | bar  |
    When I make a "GET" request to Gotenberg at the "/version" endpoint
    Then the response status code should be 401
    Then the response header "Gotenberg-Version" should be ""

  Scenario: GET /foo/version (Root Path)
    Given I have a Gotenberg container with the following environment variable(s):
      | API_ENABLE_DEBUG_ROUTE | true  |
      | API_ROOT_PATH          | /foo/ |
    When I make a "GET" request to Gotenberg at the "/foo/version" endpoint
    Then the response status code should be 200

  # Credentials alone do not turn the authentication on, and a warning says so.
  Scenario: GET /version (Credentials Without Basic Auth)
    Given I have a Gotenberg container with the following environment variable(s):
      | GOTENBERG_API_BASIC_AUTH_USERNAME | foo |
      | GOTENBERG_API_BASIC_AUTH_PASSWORD | bar |
    When I make a "GET" request to Gotenberg at the "/version" endpoint
    Then the response status code should be 200
    Then the Gotenberg container should log the following entries:
      | so basic authentication is off |
