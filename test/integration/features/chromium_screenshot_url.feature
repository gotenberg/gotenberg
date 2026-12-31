@chromium
@chromium-screenshot-url
Feature: /forms/chromium/screenshot/url

  Scenario: POST /forms/chromium/screenshot/url (Default)
    Given I have a default Gotenberg container
    Given I have a static server
    When I make a "POST" request to Gotenberg at the "/forms/chromium/screenshot/url" endpoint with the following form data and header(s):
      | url                       | {helper}/html/testdata/page-1-html/index.html | field  |
      | Gotenberg-Output-Filename | foo                                           | header |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "image/png"
    Then there should be the following file(s) in the response:
      | foo.png |

  Scenario: POST /forms/chromium/screenshot/url (JPEG)
    Given I have a default Gotenberg container
    Given I have a static server
    When I make a "POST" request to Gotenberg at the "/forms/chromium/screenshot/url" endpoint with the following form data and header(s):
      | url                       | {helper}/html/testdata/page-1-html/index.html | field  |
      | format                    | jpeg                                          | field  |
      | Gotenberg-Output-Filename | foo                                           | header |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "image/jpeg"
    Then there should be the following file(s) in the response:
      | foo.jpeg |

  Scenario: POST /forms/chromium/screenshot/url (WebP)
    Given I have a default Gotenberg container
    Given I have a static server
    When I make a "POST" request to Gotenberg at the "/forms/chromium/screenshot/url" endpoint with the following form data and header(s):
      | url                       | {helper}/html/testdata/page-1-html/index.html | field  |
      | format                    | webp                                          | field  |
      | Gotenberg-Output-Filename | foo                                           | header |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "image/webp"
    Then there should be the following file(s) in the response:
      | foo.webp |

  Scenario: POST /forms/chromium/screenshot/url (Bad Request - Missing URL)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/chromium/screenshot/url" endpoint with the following form data and header(s):
      | Gotenberg-Output-Filename | foo | header |
    Then the response status code should be 400
    Then the response header "Content-Type" should be "text/plain; charset=UTF-8"

  Scenario: POST /forms/chromium/screenshot/url (file:// scheme rejected at route layer)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/chromium/screenshot/url" endpoint with the following form data and header(s):
      | url | file:///tmp/foo/index.html | field |
    Then the response status code should be 400
    Then the response header "Content-Type" should be "text/plain; charset=UTF-8"
    Then the response body should match string:
      """
      file:// URLs are not accepted on this route. Upload the page to /forms/chromium/screenshot/html instead
      """

  # devtools:// pages expose privileged bindings such as InspectorFrontendHost,
  # so evaluating waitForExpression there could read local files. chrome://
  # pages can crash or restart the browser. Only http(s) URLs are accepted.
  Scenario Outline: POST /forms/chromium/screenshot/url (non-http(s) scheme rejected at route layer)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/chromium/screenshot/url" endpoint with the following form data and header(s):
      | url               | <url>                    | field |
      | waitForExpression | window.foo === undefined | field |
    Then the response status code should be 400
    Then the response header "Content-Type" should be "text/plain; charset=UTF-8"
    Then the response body should match string:
      """
      Invalid form data: form field 'url' must be an http:// or https:// URL
      """

    Examples:
      | url                                           |
      | devtools://devtools/bundled/devtools_app.html |
      | DEVTOOLS://devtools/bundled/devtools_app.html |
      | chrome://version                              |
      | chrome-untrusted://terminal/                  |
      | view-source:https://example.com               |
      | javascript:alert(1)                           |
      | data:text/html,foo                            |

  # The main page is the main frame's document, whatever its URL: Chromium
  # requests a path-less URL with a trailing slash, and only the target of a
  # redirect answers. A framed page is a resource.
  Scenario: POST /forms/chromium/screenshot/url (Fail On HTTP Status Codes)
    Given I have a default Gotenberg container
    Given I have a static server
    When I make a "POST" request to Gotenberg at the "/forms/chromium/screenshot/url" endpoint with the following form data and header(s):
      | url | {helper} | field |
    Then the response status code should be 409
    Then the response header "Content-Type" should be "text/plain; charset=UTF-8"
    Then the response body should match string:
      """
      Invalid HTTP status code from the main page: 404: Not Found
      """
    When I make a "POST" request to Gotenberg at the "/forms/chromium/screenshot/url" endpoint with the following form data and header(s):
      | url                           | {helper}/redirect-to-missing | field |
      | failOnResourceHttpStatusCodes | [499,599]                    | field |
    Then the response status code should be 409
    Then the response body should match string:
      """
      Invalid HTTP status code from the main page: 404: Not Found
      """
    When I make a "POST" request to Gotenberg at the "/forms/chromium/screenshot/url" endpoint with the following form data and header(s):
      | url | {helper}/iframe-missing | field |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "image/png"

  # A field the route does not read answers 400; screenshots run no stage.
  Scenario: POST /forms/chromium/screenshot/url (Unknown Form Fields)
    Given I have a default Gotenberg container
    Given I have a static server
    When I make a "POST" request to Gotenberg at the "/forms/chromium/screenshot/url" endpoint with the following form data and header(s):
      | url              | {helper}/html/testdata/page-1-html/index.html | field |
      | stages           | [{"op":"merge"}]                              | field |
      | waitWindowStatus | ready                                         | field |
    Then the response status code should be 400
    Then the response header "Content-Type" should be "text/plain; charset=UTF-8"
    Then the response body should match string:
      """
      Invalid form data: form field 'stages' is unknown to this route; screenshots take no 'stages'
      form field 'waitWindowStatus' is unknown to this route; Gotenberg 9 renamed it 'waitForWindowStatus'
      """

  @webhook
  Scenario: POST /forms/chromium/screenshot/url (Webhook)
    Given I have a default Gotenberg container
    Given I have a static server
    Given I have a webhook server
    When I make a "POST" request to Gotenberg at the "/forms/chromium/screenshot/url" endpoint with the following form data and header(s):
      | url                          | {helper}/html/testdata/page-1-html/index.html | field  |
      | Gotenberg-Output-Filename    | foo                                           | header |
      | Gotenberg-Webhook-Url        | {helper}/webhook                              | header |
      | Gotenberg-Webhook-Events-Url | {helper}/webhook/events                       | header |
    Then the response status code should be 204
    When I wait for the asynchronous request to the webhook
    Then the webhook request header "Content-Type" should be "image/png"
    Then there should be the following file(s) in the webhook request:
      | foo.png |

  Scenario: POST /forms/chromium/screenshot/url (Basic Auth)
    Given I have a Gotenberg container with the following environment variable(s):
      | API_ENABLE_BASIC_AUTH             | true |
      | GOTENBERG_API_BASIC_AUTH_USERNAME | foo  |
      | GOTENBERG_API_BASIC_AUTH_PASSWORD | bar  |
    Given I have a static server
    When I make a "POST" request to Gotenberg at the "/forms/chromium/screenshot/url" endpoint with the following form data and header(s):
      | url | {helper}/html/testdata/page-1-html/index.html | field |
    Then the response status code should be 401

  # Chromium downloads what it cannot show, and leaves the tab blank. Without an
  # answer of its own, the request would wait for a page until its timeout.
  Scenario: POST /forms/chromium/screenshot/url (Main URL Is A Download)
    Given I have a static server
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/chromium/screenshot/url" endpoint with the following form data and header(s):
      | url | {helper}/raw/testdata/page_1.pdf | field |
    Then the response status code should be 400
    Then the response body should match string:
      """
      Invalid form data: form field 'url' is invalid: the address leads to a file to download, not to a page. For a PDF, send the address in the form field 'downloadFrom' of a /forms/pdf route
      """
    When I make a "POST" request to Gotenberg at the "/forms/chromium/screenshot/url" endpoint with the following form data and header(s):
      | url | {helper}/static/testdata/page-1-html/index.html | field |
    Then the response status code should be 400

  Scenario: POST /foo/forms/chromium/screenshot/url (Root Path)
    Given I have a Gotenberg container with the following environment variable(s):
      | API_ENABLE_DEBUG_ROUTE | true  |
      | API_ROOT_PATH          | /foo/ |
    Given I have a static server
    When I make a "POST" request to Gotenberg at the "/foo/forms/chromium/screenshot/url" endpoint with the following form data and header(s):
      | url | {helper}/html/testdata/page-1-html/index.html | field |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "image/png"
