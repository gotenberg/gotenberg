@api-disable
Feature: API disable

  # A disabled engine never starts, whatever its own variables say, and the
  # health check neither waits for it nor lists it. The other one works: this
  # needs an image with both.
  Scenario: Chromium Disabled
    Given I have a Gotenberg container with the following environment variable(s):
      | API_DISABLE            | chromium |
      | CHROMIUM_AUTO_START    | true     |
      | API_ENABLE_DEBUG_ROUTE | true     |
    When I make a "GET" request to Gotenberg at the "/health" endpoint
    Then the response status code should be 200
    Then the response body should match JSON:
      """
      {
        "status": "up",
        "details": {
          "libreoffice": {
            "status": "up",
            "timestamp": "ignore"
          }
        }
      }
      """
    Then the response body should NOT contain string:
      """
      chromium
      """
    When I make a "GET" request to Gotenberg at the "/debug" endpoint
    Then the response status code should be 200
    Then the response body should match JSON:
      """
      {
        "modules": ["api", "chromium", "convert", "libreoffice", "libreoffice-api", "pdf", "webhook"],
        "flags": {
          "api-disable": "[chromium]",
          "chromium-disable-routes": "false"
        }
      }
      """
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files | testdata/page-1-html/index.html | file |
    Then the response status code should be 404
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files | testdata/page_1.docx | file |
    Then the response status code should be 200

  @chromium
  @libreoffice
  Scenario: Both Engines Disabled
    Given I have a Gotenberg container with the following environment variable(s):
      | API_DISABLE            | chromium,libreoffice |
      | CHROMIUM_AUTO_START    | true                 |
      | LIBREOFFICE_AUTO_START | true                 |
    When I make a "GET" request to Gotenberg at the "/health" endpoint
    Then the response status code should be 200
    Then the response body should match JSON:
      """
      { "status": "up" }
      """
    Then the response body should NOT contain string:
      """
      details
      """
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files | testdata/page_1.docx | file |
    Then the response status code should be 404
    When I make a "POST" request to Gotenberg at the "/forms/pdf/flatten-form" endpoint with the following form data and header(s):
      | files | testdata/page_1.pdf | file |
    Then the response status code should be 200

  # Without downloadFrom, its form field is ignored.
  @libreoffice
  Scenario: PDF Routes And downloadFrom Disabled
    Given I have a static server
    Given I have a Gotenberg container with the following environment variable(s):
      | API_DISABLE | pdf, download-from |
    When I make a "POST" request to Gotenberg at the "/forms/pdf/flatten-form" endpoint with the following form data and header(s):
      | files | testdata/page_1.pdf | file |
    Then the response status code should be 404
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files        | testdata/page_1.docx                  | file  |
      | downloadFrom | [{"url":"{helper}/canary/file.docx"}] | field |
    Then the response status code should be 200
    Then the helper server should NOT have received a canary request

  @libreoffice
  Scenario: Stages Disabled
    Given I have a Gotenberg container with the following environment variable(s):
      | API_DISABLE | stages |
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files  | testdata/page_1.docx | file  |
      | stages | [{"op":"merge"}]     | field |
    Then the response status code should be 400
    Then the response body should match string:
      """
      Invalid form data: form field 'stages' is disabled on this instance; send the request without it
      """

  # Without the webhook, its headers are ignored: the response carries the file.
  Scenario: Webhook Disabled
    Given I have a Gotenberg container with the following environment variable(s):
      | API_DISABLE | webhook |
    Given I have a webhook server
    When I make a "POST" request to Gotenberg at the "/forms/pdf/flatten-form" endpoint with the following form data and header(s):
      | files                        | testdata/page_1.pdf     | file   |
      | Gotenberg-Webhook-Url        | {helper}/webhook        | header |
      | Gotenberg-Webhook-Events-Url | {helper}/webhook/events | header |
    Then the response status code should be 200
    Then there should be 1 PDF(s) in the response

  Scenario: Deprecated Variables
    Given I have a Gotenberg container with the following environment variable(s):
      | API_DISABLE             | libreoffice |
      | CHROMIUM_DISABLE_ROUTES | true        |
    When I make a "GET" request to Gotenberg at the "/health" endpoint
    Then the response status code should be 200
    Then the response body should match JSON:
      """
      { "status": "up" }
      """
    Then the response body should NOT contain string:
      """
      details
      """
    Then the Gotenberg container should log the following entries:
      | --chromium-disable-routes (CHROMIUM_DISABLE_ROUTES) is deprecated |
