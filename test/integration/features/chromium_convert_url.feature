# TODO:
# 1. JavaScript disabled on some feature.

@chromium
@chromium-convert-url
Feature: /forms/chromium/convert/url

  Scenario: POST /forms/chromium/convert/url (Default)
    Given I have a default Gotenberg container
    Given I have a static server
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/url" endpoint with the following form data and header(s):
      | url                       | {helper}/html/testdata/page-1-html/index.html | field  |
      | Gotenberg-Output-Filename | foo                                           | header |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "application/pdf"
    Then there should be 1 PDF(s) in the response
    Then there should be the following file(s) in the response:
      | foo.pdf |
    Then the "foo.pdf" PDF should have 1 page(s)
    Then the "foo.pdf" PDF should have the following content at page 1:
      """
      Page 1
      """

  # The outbound checks and the pinning proxy apply the host-resolver rules, so
  # a host only a rule knows still reaches its target, on the rule's port, while
  # the URL keeps its own host. The allow-list is cleared, as a match would
  # skip resolution.
  Scenario: POST /forms/chromium/convert/url (Host-resolver rules)
    Given I have a static server
    Given I have a Gotenberg container with the following environment variable(s):
      | CHROMIUM_ALLOW_LIST          |                               |
      | CHROMIUM_HOST_RESOLVER_RULES | MAP mapped.test {helper-host} |
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/url" endpoint with the following form data and header(s):
      | url                       | http://mapped.test/html/testdata/page-1-html/index.html | field  |
      | Gotenberg-Output-Filename | foo                                                     | header |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "application/pdf"
    Then there should be the following file(s) in the response:
      | foo.pdf |
    Then the "foo.pdf" PDF should have the following content at page 1:
      """
      Page 1
      """

  # Each conversion runs in its own browser context, so localStorage never
  # carries over.
  Scenario: POST /forms/chromium/convert/url (localStorage isolated per conversion)
    Given I have a default Gotenberg container
    Given I have a static server
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/url" endpoint with the following form data and header(s):
      | url                       | {helper}/html/testdata/local-storage-html/index.html | field  |
      | Gotenberg-Output-Filename | foo                                                  | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF should have content matching "localStorageCount=1" at page 1
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/url" endpoint with the following form data and header(s):
      | url                       | {helper}/html/testdata/local-storage-html/index.html | field  |
      | Gotenberg-Output-Filename | foo                                                  | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF should have content matching "localStorageCount=1" at page 1

  # With --chromium-shared-browser-context, localStorage is per-origin and
  # shared by the long-lived browser, so without clearing it accumulates
  # across same-origin conversions.
  # See https://github.com/gotenberg/gotenberg/issues/919.
  Scenario: POST /forms/chromium/convert/url (localStorage leaks in a shared browser context)
    Given I have a Gotenberg container with the following environment variable(s):
      | CHROMIUM_SHARED_BROWSER_CONTEXT | true |
    Given I have a static server
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/url" endpoint with the following form data and header(s):
      | url                       | {helper}/html/testdata/local-storage-html/index.html | field  |
      | Gotenberg-Output-Filename | foo                                                  | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF should have content matching "localStorageCount=1" at page 1
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/url" endpoint with the following form data and header(s):
      | url                       | {helper}/html/testdata/local-storage-html/index.html | field  |
      | Gotenberg-Output-Filename | foo                                                  | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF should have content matching "localStorageCount=2" at page 1

  # With --chromium-clear-storage every conversion in a shared browser context
  # clears the origin's localStorage first, so the counter never carries over.
  # See https://github.com/gotenberg/gotenberg/issues/919.
  Scenario: POST /forms/chromium/convert/url (Clear Storage)
    Given I have a Gotenberg container with the following environment variable(s):
      | CHROMIUM_SHARED_BROWSER_CONTEXT | true |
      | CHROMIUM_CLEAR_STORAGE          | true |
    Given I have a static server
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/url" endpoint with the following form data and header(s):
      | url                       | {helper}/html/testdata/local-storage-html/index.html | field  |
      | Gotenberg-Output-Filename | foo                                                  | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF should have content matching "localStorageCount=1" at page 1
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/url" endpoint with the following form data and header(s):
      | url                       | {helper}/html/testdata/local-storage-html/index.html | field  |
      | Gotenberg-Output-Filename | foo                                                  | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF should have content matching "localStorageCount=1" at page 1

  Scenario: POST /forms/chromium/convert/url (Custom HTTP Headers)
    Given I have a default Gotenberg container
    Given I have a static server
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/url" endpoint with the following form data and header(s):
      | url                       | {helper}/html/testdata/page-1-html/index.html                                                                                                                                                                | field  |
      | userAgent                 | Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko)                                                                                                                                       | field  |
      | extraHttpHeaders          | {"X-Header":"foo","X-Scoped-Header-1":"bar;scope=https?:\\/\\/([a-zA-Z0-9-]+\\\\.)*domain\\\\.com\\/.*","X-Scoped-Header-2":"baz;scope=https?:\\/\\/([a-zA-Z0-9-]+\\\\.)*docker\\\\.internal:(\\\\d+)\\/.*"} | field  |
      | Gotenberg-Output-Filename | foo                                                                                                                                                                                                          | header |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "application/pdf"
    Then there should be 1 PDF(s) in the response
    Then there should be the following file(s) in the response:
      | foo.pdf |
    Then the server request header "User-Agent" should be "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko)"
    Then the server request header "X-Header" should be "foo"
    Then the server request header "X-Scoped-Header-1" should be ""
    Then the server request header "X-Scoped-Header-2" should be "baz"

  # The headless shell sends no Accept-Language header of its own.
  Scenario: POST /forms/chromium/convert/url (Accept-Language)
    Given I have a default Gotenberg container
    Given I have a static server
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/url" endpoint with the following form data and header(s):
      | url | {helper}/html/testdata/page-1-html/index.html | field |
    Then the response status code should be 200
    Then the server request header "Accept-Language" should be "en-US,en"
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/url" endpoint with the following form data and header(s):
      | url    | {helper}/html/testdata/page-1-html/index.html | field |
      | locale | de-DE                                         | field |
    Then the response status code should be 200
    Then the server request header "Accept-Language" should contain "de-DE,de"
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/url" endpoint with the following form data and header(s):
      | url              | {helper}/html/testdata/page-1-html/index.html | field |
      | extraHttpHeaders | {"Accept-Language":"es"}                      | field |
    Then the response status code should be 200
    Then the server request header "Accept-Language" should be "es"

  Scenario: POST /forms/chromium/convert/url (Custom HTTP Header Value Starting With Scope)
    Given I have a default Gotenberg container
    Given I have a static server
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/url" endpoint with the following form data and header(s):
      | url              | {helper}/html/testdata/page-1-html/index.html | field |
      | extraHttpHeaders | {"X-Mode":"scoped;scope=.*"}                  | field |
    Then the response status code should be 200
    Then the server request header "X-Mode" should be "scoped"

  Scenario: POST /forms/chromium/convert/url (Cookies)
    Given I have a default Gotenberg container
    Given I have a static server
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/url" endpoint with the following form data and header(s):
      | url                       | {helper}/html/testdata/page-1-html/index.html                                                                        | field  |
      | cookies                   | [{"name":"cookie_1","value":"foo","domain":"{helper-host}"},{"name":"cookie_2","value":"bar","domain":"domain.com"}] | field  |
      | Gotenberg-Output-Filename | foo                                                                                                                  | header |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "application/pdf"
    Then there should be 1 PDF(s) in the response
    Then there should be the following file(s) in the response:
      | foo.pdf |
    Then the server request cookie "cookie_1" should be "foo"
    Then the server request cookie "cookie_2" should be ""

  # A cookie set by one conversion must not reach the next one.
  Scenario: POST /forms/chromium/convert/url (Cookies isolated per conversion)
    Given I have a default Gotenberg container
    Given I have a static server
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/url" endpoint with the following form data and header(s):
      | url     | {helper}/html/testdata/page-1-html/index.html                | field |
      | cookies | [{"name":"cookie_1","value":"foo","domain":"{helper-host}"}] | field |
    Then the response status code should be 200
    Then the server request cookie "cookie_1" should be "foo"
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/url" endpoint with the following form data and header(s):
      | url | {helper}/html/testdata/page-1-html/index.html | field |
    Then the response status code should be 200
    Then the server request cookie "cookie_1" should be ""

  # With --chromium-shared-browser-context, cookies carry over between
  # conversions.
  Scenario: POST /forms/chromium/convert/url (Cookies in a shared browser context)
    Given I have a Gotenberg container with the following environment variable(s):
      | CHROMIUM_SHARED_BROWSER_CONTEXT | true |
    Given I have a static server
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/url" endpoint with the following form data and header(s):
      | url     | {helper}/html/testdata/page-1-html/index.html                | field |
      | cookies | [{"name":"cookie_1","value":"foo","domain":"{helper-host}"}] | field |
    Then the response status code should be 200
    Then the server request cookie "cookie_1" should be "foo"
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/url" endpoint with the following form data and header(s):
      | url | {helper}/html/testdata/page-1-html/index.html | field |
    Then the response status code should be 200
    Then the server request cookie "cookie_1" should be "foo"

  # See https://github.com/gotenberg/gotenberg/issues/1130.
  Scenario: POST /forms/chromium/convert/url (case-insensitive sameSite)
    Given I have a default Gotenberg container
    Given I have a static server
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/url" endpoint with the following form data and header(s):
      | url                       | {helper}/html/testdata/page-1-html/index.html                                                                                         | field  |
      | cookies                   | [{"name":"cookie_1","value":"foo","domain":"{helper-host}"},{"name":"cookie_2","value":"bar","domain":"domain.com","sameSite":"lax"}] | field  |
      | Gotenberg-Output-Filename | foo                                                                                                                                   | header |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "application/pdf"
    Then there should be 1 PDF(s) in the response
    Then there should be the following file(s) in the response:
      | foo.pdf |
    Then the server request cookie "cookie_1" should be "foo"
    Then the server request cookie "cookie_2" should be ""

  Scenario: POST /forms/chromium/convert/url (Wait For Selector)
    Given I have a default Gotenberg container
    Given I have a static server
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/url" endpoint with the following form data and header(s):
      | url                       | {helper}/html/testdata/feature-rich-html-remote/index.html | field  |
      | Gotenberg-Output-Filename | foo                                                        | header |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "application/pdf"
    Then there should be 1 PDF(s) in the response
    Then there should be the following file(s) in the response:
      | foo.pdf |
    Then the "foo.pdf" PDF should have 1 page(s)
    Then the "foo.pdf" PDF should NOT have the following content at page 1:
      """
      Wait on selector returns true.
      """
    Given I have a static server
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/url" endpoint with the following form data and header(s):
      | url                       | {helper}/html/testdata/feature-rich-html-remote/index.html | field  |
      | waitForSelector           | #wait-selector                                             | field  |
      | Gotenberg-Output-Filename | foo                                                        | header |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "application/pdf"
    Then there should be 1 PDF(s) in the response
    Then there should be the following file(s) in the response:
      | foo.pdf |
    Then the "foo.pdf" PDF should have 1 page(s)
    Then the "foo.pdf" PDF should have the following content at page 1:
      """
      Wait on selector returns true.
      """

  Scenario: POST /forms/chromium/convert/url (Emulated Media Features)
    Given I have a default Gotenberg container
    Given I have a static server
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/url" endpoint with the following form data and header(s):
      | url                       | {helper}/html/testdata/feature-rich-html-remote/index.html | field  |
      | Gotenberg-Output-Filename | foo                                                        | header |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "application/pdf"
    Then there should be 1 PDF(s) in the response
    Then there should be the following file(s) in the response:
      | foo.pdf |
    Then the "foo.pdf" PDF should have 1 page(s)
    Then the "foo.pdf" PDF should NOT have the following content at page 1:
      """
      Prefers reduced motion.
      """
    Given I have a static server
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/url" endpoint with the following form data and header(s):
      | url                       | {helper}/html/testdata/feature-rich-html-remote/index.html | field  |
      | emulatedMediaFeatures     | {"prefers-reduced-motion":"reduce"}                        | field  |
      | Gotenberg-Output-Filename | foo                                                        | header |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "application/pdf"
    Then there should be 1 PDF(s) in the response
    Then there should be the following file(s) in the response:
      | foo.pdf |
    Then the "foo.pdf" PDF should have 1 page(s)
    Then the "foo.pdf" PDF should have the following content at page 1:
      """
      Prefers reduced motion.
      """
    Given I have a static server
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/url" endpoint with the following form data and header(s):
      | url                       | {helper}/html/testdata/feature-rich-html-remote/index.html | field  |
      | emulatedMediaType         | screen                                                     | field  |
      | emulatedMediaFeatures     | {"prefers-reduced-motion":"reduce"}                        | field  |
      | Gotenberg-Output-Filename | foo                                                        | header |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "application/pdf"
    Then there should be 1 PDF(s) in the response
    Then there should be the following file(s) in the response:
      | foo.pdf |
    Then the "foo.pdf" PDF should have 1 page(s)
    Then the "foo.pdf" PDF should have the following content at page 1:
      """
      Emulated media type is 'screen'.
      """
    Then the "foo.pdf" PDF should have the following content at page 1:
      """
      Prefers reduced motion.
      """
    Then the "foo.pdf" PDF should NOT have the following content at page 1:
      """
      Emulated media type is 'print'.
      """
    Given I have a static server
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/url" endpoint with the following form data and header(s):
      | url                       | {helper}/html/testdata/feature-rich-html-remote/index.html | field  |
      | emulatedMediaType         | print                                                      | field  |
      | emulatedMediaFeatures     | {"prefers-reduced-motion":"reduce"}                        | field  |
      | Gotenberg-Output-Filename | foo                                                        | header |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "application/pdf"
    Then there should be 1 PDF(s) in the response
    Then there should be the following file(s) in the response:
      | foo.pdf |
    Then the "foo.pdf" PDF should have 1 page(s)
    Then the "foo.pdf" PDF should have the following content at page 1:
      """
      Emulated media type is 'print'.
      """
    Then the "foo.pdf" PDF should have the following content at page 1:
      """
      Prefers reduced motion.
      """
    Then the "foo.pdf" PDF should NOT have the following content at page 1:
      """
      Emulated media type is 'screen'.
      """

  Scenario: POST /forms/chromium/convert/url (Default Allow / Deny Lists)
    Given I have a default Gotenberg container
    Given I have a static server
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/url" endpoint with the following form data and header(s):
      | url | {helper}/html/testdata/feature-rich-html-remote/index.html | field |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "application/pdf"
    Then there should be 1 PDF(s) in the response
    Then the Gotenberg container should NOT log the following entries:
      # Modern browsers block file URIs from being loaded into iframes when the parent page is served over HTTP/HTTPS.
      | "url":"file:///etc/passwd","rule":"deny-list" |

  Scenario: POST /forms/chromium/convert/url (Main URL does NOT match allowed list)
    Given I have a Gotenberg container with the following environment variable(s):
      | CHROMIUM_ALLOW_LIST | ^file:(?!//\\/tmp/).* |
    Given I have a static server
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/url" endpoint with the following form data and header(s):
      | url | {helper}/html/testdata/feature-rich-html-remote/index.html | field |
    Then the response status code should be 403
    Then the response header "Content-Type" should be "text/plain; charset=UTF-8"
    Then the response body should match string:
      """
      Forbidden
      """

  Scenario: POST /forms/chromium/convert/url (Main URL does match denied list)
    Given I have a Gotenberg container with the following environment variable(s):
      | CHROMIUM_ALLOW_LIST |         |
      | CHROMIUM_DENY_LIST  | ^http.* |
    Given I have a static server
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/url" endpoint with the following form data and header(s):
      | url | {helper}/html/testdata/feature-rich-html-remote/index.html | field |
    Then the response status code should be 403
    Then the response header "Content-Type" should be "text/plain; charset=UTF-8"
    Then the response body should match string:
      """
      Forbidden
      """

  Scenario: POST /forms/chromium/convert/url (Request does not match the allowed list)
    Given I have a Gotenberg container with the following environment variable(s):
      | CHROMIUM_ALLOW_LIST | ^.* |
    Given I have a static server
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/url" endpoint with the following form data and header(s):
      | url | {helper}/html/testdata/feature-rich-html-remote/index.html | field |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "application/pdf"
    Then there should be 1 PDF(s) in the response
    Then the Gotenberg container should NOT log the following entries:
      # Modern browsers block file URIs from being loaded into iframes when the parent page is served over HTTP/HTTPS.
      | "url":"file:///etc/passwd","rule":"allow-list" |

  Scenario: POST /forms/chromium/convert/url (file:// scheme rejected at route layer)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/url" endpoint with the following form data and header(s):
      | url | file:///tmp/foo/index.html | field |
    Then the response status code should be 400
    Then the response header "Content-Type" should be "text/plain; charset=UTF-8"
    Then the response body should match string:
      """
      file:// URLs are not accepted on this route. Upload the page to /forms/chromium/convert/html instead
      """

  # devtools:// pages expose privileged bindings such as InspectorFrontendHost,
  # so evaluating waitForExpression there could read local files. chrome://
  # pages can crash or restart the browser. Only http(s) URLs are accepted.
  Scenario Outline: POST /forms/chromium/convert/url (non-http(s) scheme rejected at route layer)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/url" endpoint with the following form data and header(s):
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

  # A host that does not resolve is the client's mistake, and says nothing of
  # the filters. An allow-list match skips the lookup: none here.
  Scenario: POST /forms/chromium/convert/url (Main URL With An Unresolvable Host)
    Given I have a Gotenberg container with the following environment variable(s):
      | CHROMIUM_ALLOW_LIST |  |
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/url" endpoint with the following form data and header(s):
      | url | http://nope.invalid/ | field |
    Then the response status code should be 400
    Then the response body should match string:
      """
      Invalid form data: form field 'url' is invalid: the host 'nope.invalid' does not resolve
      """

  # Chromium downloads what it cannot show, and leaves the tab blank. Without an
  # answer of its own, the request would wait for a page until its timeout.
  Scenario: POST /forms/chromium/convert/url (Main URL Is A Download)
    Given I have a static server
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/url" endpoint with the following form data and header(s):
      | url | {helper}/raw/testdata/page_1.pdf | field |
    Then the response status code should be 400
    Then the response body should match string:
      """
      Invalid form data: form field 'url' is invalid: the address leads to a file to download, not to a page. For a PDF, send the address in the form field 'downloadFrom' of a /forms/pdf route
      """
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/url" endpoint with the following form data and header(s):
      | url | {helper}/static/testdata/page-1-html/index.html | field |
    Then the response status code should be 400

  Scenario: POST /forms/chromium/convert/url (Main URL resolves to a non-public IP, permissive default)
    Given I have a Gotenberg container with the following environment variable(s):
      | CHROMIUM_ALLOW_LIST |  |
    Given I have a static server
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/url" endpoint with the following form data and header(s):
      | url | {helper}/html/testdata/page-1-html/index.html | field |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "application/pdf"
    Then there should be 1 PDF(s) in the response

  @chromium-ssrf
  Scenario: POST /forms/chromium/convert/url (Main URL is a non-public IP literal, deny-private-ips on)
    Given I have a Gotenberg container with the following environment variable(s):
      | CHROMIUM_ALLOW_LIST       |      |
      | CHROMIUM_DENY_PRIVATE_IPS | true |
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/url" endpoint with the following form data and header(s):
      | url | http://127.0.0.1/ | field |
    Then the response status code should be 403
    Then the response header "Content-Type" should be "text/plain; charset=UTF-8"
    Then the response body should match string:
      """
      Forbidden
      """

  # IPv6 loopback literal is parsed as an IP and rejected by the IP-class check,
  # like the IPv4 loopback literal above.
  @chromium-ssrf
  Scenario: POST /forms/chromium/convert/url (Main URL is an IPv6 loopback literal, deny-private-ips on)
    Given I have a Gotenberg container with the following environment variable(s):
      | CHROMIUM_ALLOW_LIST       |      |
      | CHROMIUM_DENY_PRIVATE_IPS | true |
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/url" endpoint with the following form data and header(s):
      | url | http://[::1]/ | field |
    Then the response status code should be 403
    Then the response header "Content-Type" should be "text/plain; charset=UTF-8"
    Then the response body should match string:
      """
      Forbidden
      """

  # An alternate IP encoding (decimal for 127.0.0.1) that Chromium would read
  # as loopback but the resolver rejects as a hostname. It must fail closed as
  # filtered (a generic 403), not surface as a 500.
  @chromium-ssrf
  Scenario: POST /forms/chromium/convert/url (Main URL is a decimal-encoded loopback IP, deny-private-ips on)
    Given I have a Gotenberg container with the following environment variable(s):
      | CHROMIUM_ALLOW_LIST       |      |
      | CHROMIUM_DENY_PRIVATE_IPS | true |
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/url" endpoint with the following form data and header(s):
      | url | http://2130706433/ | field |
    Then the response status code should be 403
    Then the response header "Content-Type" should be "text/plain; charset=UTF-8"
    Then the response body should match string:
      """
      Forbidden
      """

  # A classic SSRF vector: an allow-listed URL that redirects to an internal
  # address. The redirected request must not inherit the initial URL's
  # allow-list pass. listenForEventRequestPaused re-validates it; it does not
  # match the allow-list, so it is blocked, as the initial URL would be.
  @chromium-ssrf
  Scenario: POST /forms/chromium/convert/url (Redirect to a non-allow-listed address is re-filtered)
    Given I have a Gotenberg container with the following environment variable(s):
      | CHROMIUM_ALLOW_LIST | ^https?://host\\.docker\\.internal(:[0-9]+)?/ |
    Given I have a static server
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/url" endpoint with the following form data and header(s):
      | url | {helper}/redirect-to-private | field |
    Then the response status code should be 403
    Then the response body should match string:
      """
      Forbidden
      """
    Then the Gotenberg container should log the following entries:
      | "url":"http://127.0.0.1:9999/redirected","rule":"allow-list" |

  # Control for the managed policy scenarios below: Chromium refuses the
  # certificate authority of the helper server unless a policy lists it.
  Scenario: POST /forms/chromium/convert/url (Unknown certificate authority)
    Given I have a static server
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/url" endpoint with the following form data and header(s):
      | url | {helper-tls}/html/testdata/page-1-html/index.html | field |
    Then the response status code should be 400
    Then the response body should contain string:
      """
      net::ERR_CERT_AUTHORITY_INVALID
      """

  Scenario: POST /forms/chromium/convert/url (Certificate authority of a managed policy)
    Given I have a static server
    Given I have a Gotenberg container with the following managed policy file(s):
      | corporate.json | {"CACertificates": ["{helper-ca}"]} |
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/url" endpoint with the following form data and header(s):
      | url                       | {helper-tls}/html/testdata/page-1-html/index.html | field  |
      | Gotenberg-Output-Filename | foo                                               | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF should have the following content at page 1:
      """
      Page 1
      """

  # The last file that sets a policy wins: this one comes after the file of the
  # image.
  Scenario: POST /forms/chromium/convert/url (Distrusted certificate authority of a managed policy)
    Given I have a static server
    Given I have a Gotenberg container with the following managed policy file(s):
      | corporate.json | {"CACertificates": ["{helper-ca}"]}           |
      | refused.json   | {"CADistrustedCertificates": ["{helper-ca}"]} |
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/url" endpoint with the following form data and header(s):
      | url | {helper-tls}/html/testdata/page-1-html/index.html | field |
    Then the response status code should be 400
    Then the response body should contain string:
      """
      net::ERR_CERT_AUTHORITY_INVALID
      """

  # Control for the canary scenarios below: with no filter in the way, the
  # canary page's resources reach the helper server. Without it, a canary
  # that stays silent could mean a broken page, not a working filter.
  @chromium-ssrf
  Scenario: POST /forms/chromium/convert/url (Canary resources load when no filter refuses them)
    Given I have a static server
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/url" endpoint with the following form data and header(s):
      | url       | {helper}/canary-page/testdata/canary-html/index.html | field |
      | waitDelay | 1s                                                   | field |
    Then the response status code should be 200
    Then the helper server should have received the following canary request(s):
      | style.css      |
      | script.js      |
      | font.woff2     |
      | background.png |
      | image.png      |
      | frame.html     |
      | fetch          |
      | xhr            |
      | beacon         |
      | eventsource    |

  # The deny-list names every canary resource: style sheet, script, font,
  # background, image, frame, fetch, XHR, beacon and EventSource. A logged
  # refusal is not enough; none of them may reach the helper server.
  @chromium-ssrf
  Scenario: POST /forms/chromium/convert/url (Canary resources in the deny-list never leave)
    Given I have a static server
    Given I have a Gotenberg container with the following environment variable(s):
      | CHROMIUM_DENY_LIST | ^{helper}/canary/ |
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/url" endpoint with the following form data and header(s):
      | url       | {helper}/canary-page/testdata/canary-html/index.html | field |
      | waitDelay | 1s                                                   | field |
    Then the response status code should be 200
    Then the helper server should NOT have received a canary request

  # Control for the WebSocket canary scenarios below: with no filter in the
  # way, the handshake reaches the helper server.
  @chromium-ssrf
  Scenario: POST /forms/chromium/convert/url (Canary WebSocket loads when no filter refuses it)
    Given I have a static server
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/url" endpoint with the following form data and header(s):
      | url       | {helper}/canary-page/testdata/canary-websocket-html/index.html | field |
      | waitDelay | 1s                                                             | field |
    Then the response status code should be 200
    Then the helper server should have received the following canary request(s):
      | websocket |

  # The pinning proxy sees only the host and port of a WebSocket tunnel, so a
  # deny-list rule that names a path cannot sever the handshake. The
  # conversion fails with a 403 instead, so that nothing the page read
  # through the WebSocket reaches the client. See
  # listenForEventWebSocketCreated.
  @chromium-ssrf
  Scenario: POST /forms/chromium/convert/url (Canary WebSocket in a path deny-list rule fails the conversion)
    Given I have a static server
    Given I have a Gotenberg container with the following environment variable(s):
      | CHROMIUM_DENY_LIST | ^ws://{helper-host}/canary/ |
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/url" endpoint with the following form data and header(s):
      | url       | {helper}/canary-page/testdata/canary-websocket-html/index.html | field |
      | waitDelay | 1s                                                             | field |
    Then the response status code should be 403

  # The allow-list admits the page but not its WebSocket: the pinning proxy
  # refuses the tunnel, so the handshake never reaches the helper server.
  @chromium-ssrf
  Scenario: POST /forms/chromium/convert/url (Canary WebSocket outside the allow-list never leaves)
    Given I have a static server
    Given I have a Gotenberg container with the following environment variable(s):
      | CHROMIUM_ALLOW_LIST | ^{helper}/canary-page/ |
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/url" endpoint with the following form data and header(s):
      | url       | {helper}/canary-page/testdata/canary-websocket-html/index.html | field |
      | waitDelay | 1s                                                             | field |
    Then the response status code should be 200
    Then the helper server should NOT have received a canary request

  # The main URL passes the deny-list, but redirects to one it names. The
  # redirected request must be refused before it leaves.
  @chromium-ssrf
  Scenario: POST /forms/chromium/convert/url (Redirect to a canary in the deny-list never leaves)
    Given I have a static server
    Given I have a Gotenberg container with the following environment variable(s):
      | CHROMIUM_DENY_LIST | ^{helper}/canary/ |
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/url" endpoint with the following form data and header(s):
      | url | {helper}/canary-redirect/main | field |
    Then the response status code should be 403
    Then the response body should match string:
      """
      Forbidden
      """
    Then the helper server should NOT have received a canary request

  # The helper server resolves to a non-public address: the main URL must be
  # refused before Chromium navigates to it.
  @chromium-ssrf
  Scenario: POST /forms/chromium/convert/url (Main URL canary on a non-public address never leaves)
    Given I have a static server
    Given I have a Gotenberg container with the following environment variable(s):
      | CHROMIUM_ALLOW_LIST       |      |
      | CHROMIUM_DENY_PRIVATE_IPS | true |
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/url" endpoint with the following form data and header(s):
      | url | {helper}/canary/main | field |
    Then the response status code should be 403
    Then the helper server should NOT have received a canary request

  # The outbound deny rules hold whatever the allow-list matches: the harness
  # sets it to every URL.
  @chromium-ssrf
  Scenario: POST /forms/chromium/convert/url (Main URL canary on an outbound-denied address never leaves)
    Given I have a static server
    Given I have a Gotenberg container with the following environment variable(s):
      | CHROMIUM_ALLOW_LIST | .+      |
      | OUTBOUND_DENY       | private |
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/url" endpoint with the following form data and header(s):
      | url | {helper}/canary/main | field |
    Then the response status code should be 403
    Then the response body should match string:
      """
      Forbidden
      """
    Then the helper server should NOT have received a canary request

  # An outbound exception wins over what is denied, for the page and for its
  # resources.
  @chromium-ssrf
  Scenario: POST /forms/chromium/convert/url (Canary resources load from an outbound-excepted host)
    Given I have a static server
    Given I have a Gotenberg container with the following environment variable(s):
      | CHROMIUM_ALLOW_LIST           |                      |
      | OUTBOUND_DENY                 | all                  |
      | CHROMIUM_OUTBOUND_DENY_EXCEPT | host.docker.internal |
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/url" endpoint with the following form data and header(s):
      | url       | {helper}/canary-page/testdata/canary-html/index.html | field |
      | waitDelay | 1s                                                   | field |
    Then the response status code should be 200
    Then the helper server should have received the following canary request(s):
      | style.css   |
      | script.js   |
      | image.png   |
      | fetch       |
      | eventsource |

  # The main URL is an exception, the address it redirects to is not.
  @chromium-ssrf
  Scenario: POST /forms/chromium/convert/url (Redirect to an outbound-denied address is refused)
    Given I have a Gotenberg container with the following environment variable(s):
      | CHROMIUM_ALLOW_LIST  |                      |
      | OUTBOUND_DENY        | private              |
      | OUTBOUND_DENY_EXCEPT | host.docker.internal |
    Given I have a static server
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/url" endpoint with the following form data and header(s):
      | url | {helper}/redirect-to-private | field |
    Then the response status code should be 403
    Then the response body should match string:
      """
      Forbidden
      """
    Then the Gotenberg container should log the following entries:
      | "url":"http://127.0.0.1:9999/redirected","rule":"outbound-deny","value":"private" |

  Scenario: POST /forms/chromium/convert/url (Main URL resolves to a non-public IP, deny-private-ips on with allow-list bypass)
    Given I have a Gotenberg container with the following environment variable(s):
      | CHROMIUM_ALLOW_LIST       | .+   |
      | CHROMIUM_DENY_PRIVATE_IPS | true |
    Given I have a static server
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/url" endpoint with the following form data and header(s):
      | url | {helper}/html/testdata/page-1-html/index.html | field |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "application/pdf"
    Then there should be 1 PDF(s) in the response

  # Chromium names the lifecycle event networkAlmostIdle; waiting for it must
  # not run out the time limit.
  Scenario: POST /forms/chromium/convert/url (Network Almost Idle)
    Given I have a default Gotenberg container
    Given I have a static server
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/url" endpoint with the following form data and header(s):
      | url                        | {helper}/html/testdata/page-1-html/index.html | field |
      | skipNetworkAlmostIdleEvent | false                                         | field |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "application/pdf"
    Then there should be 1 PDF(s) in the response

  # The main page is the main frame's document, whatever its URL: Chromium
  # requests a path-less URL with a trailing slash, and only the target of a
  # redirect answers. A framed page is a resource.
  Scenario: POST /forms/chromium/convert/url (Fail On HTTP Status Codes)
    Given I have a default Gotenberg container
    Given I have a static server
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/url" endpoint with the following form data and header(s):
      | url | {helper} | field |
    Then the response status code should be 409
    Then the response header "Content-Type" should be "text/plain; charset=UTF-8"
    Then the response body should match string:
      """
      Invalid HTTP status code from the main page: 404: Not Found
      """
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/url" endpoint with the following form data and header(s):
      | url                           | {helper}/redirect-to-missing | field |
      | failOnResourceHttpStatusCodes | [499,599]                    | field |
    Then the response status code should be 409
    Then the response body should match string:
      """
      Invalid HTTP status code from the main page: 404: Not Found
      """
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/url" endpoint with the following form data and header(s):
      | url | {helper}/iframe-missing | field |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "application/pdf"

  # Chromium draws an error page of its own for these, which is no conversion.
  Scenario: POST /forms/chromium/convert/url (Main Page Fails To Load)
    Given I have a default Gotenberg container
    Given I have a static server
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/url" endpoint with the following form data and header(s):
      | url | {helper}/redirect-loop | field |
    Then the response status code should be 400
    Then the response body should match string:
      """
      Chromium returned net::ERR_TOO_MANY_REDIRECTS: loading failed
      """
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/url" endpoint with the following form data and header(s):
      | url | http://host.docker.internal:6000/ | field |
    Then the response status code should be 400
    Then the response body should match string:
      """
      Chromium returned net::ERR_UNSAFE_PORT: loading failed
      """

  # The helper server stands for the proxy: the iframe is a page of another site.
  Scenario: POST /forms/chromium/convert/url (Remote Iframe)
    Given I have a static server
    Given I have a Gotenberg container with the following environment variable(s):
      | CHROMIUM_PROXY_SERVER | {helper} |
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/url" endpoint with the following form data and header(s):
      | url                       | http://192.0.2.1:8080/iframe-remote | field  |
      | Gotenberg-Output-Filename | foo                                 | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF should have the following content at page 1:
      """
      Remote frame
      """

  # Chromium blocks these responses, and reports their status apart. The helper
  # server stands for the proxy: the resources come from another site.
  Scenario: POST /forms/chromium/convert/url (Fail On Resource HTTP Status Codes - Blocked Responses)
    Given I have a static server
    Given I have a Gotenberg container with the following environment variable(s):
      | CHROMIUM_PROXY_SERVER | {helper} |
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/url" endpoint with the following form data and header(s):
      | url                           | http://192.0.2.1:8080/blocked-responses | field |
      | failOnResourceHttpStatusCodes | [499,599]                               | field |
    Then the response status code should be 409
    Then the response body should contain string:
      """
      http://192.0.2.2:8080/missing/style.css - 404: Not Found
      """
    Then the response body should contain string:
      """
      http://192.0.2.2:8080/missing/script.js - 404: Not Found
      """
    Then the response body should contain string:
      """
      http://192.0.2.2:8080/missing/font.woff2 - 404: Not Found
      """
    Then the response body should contain string:
      """
      http://192.0.2.2:8080/missing/image.png - 404: Not Found
      """
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/url" endpoint with the following form data and header(s):
      | url                             | http://192.0.2.1:8080/blocked-responses | field |
      | failOnResourceHttpStatusCodes   | [499,599]                               | field |
      | ignoreResourceHttpStatusDomains | ["192.0.2.2"]                           | field |
    Then the response status code should be 200
    # The image that answers 200 stays broken, without failing the conversion.
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/url" endpoint with the following form data and header(s):
      | url                         | http://192.0.2.1:8080/blocked-responses | field |
      | failOnResourceLoadingFailed | true                                    | field |
    Then the response status code should be 200

  # An iframe whose page refuses framing is a resource too: the conversion
  # leaves it blank, as Chrome does, unless resource loading failures fail it.
  Scenario: POST /forms/chromium/convert/url (Iframe Refusing Framing)
    Given I have a default Gotenberg container
    Given I have a static server
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/url" endpoint with the following form data and header(s):
      | url | {helper}/iframe-refuses-framing | field |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "application/pdf"
    Then there should be 1 PDF(s) in the response
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/url" endpoint with the following form data and header(s):
      | url                         | {helper}/iframe-refuses-framing | field |
      | failOnResourceLoadingFailed | true                            | field |
    Then the response status code should be 409
    Then the response body should contain string:
      """
      Chromium failed to load resources
      """
    Then the response body should contain string:
      """
      /refuses-framing: net::ERR_BLOCKED_BY_RESPONSE
      """

  # A field the route does not read answers 400, and a Gotenberg 8 one says what
  # replaced it.
  Scenario: POST /forms/chromium/convert/url (Unknown Form Fields)
    Given I have a default Gotenberg container
    Given I have a static server
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/url" endpoint with the following form data and header(s):
      | url       | {helper}/html/testdata/page-1-html/index.html | field |
      | landscpae | true                                          | field |
      | pdfa      | PDF/A-2b                                      | field |
    Then the response status code should be 400
    Then the response header "Content-Type" should be "text/plain; charset=UTF-8"
    Then the response body should match string:
      """
      Invalid form data: form field 'landscpae' is unknown to this route; did you mean 'landscape'?
      form field 'pdfa' is unknown to this route; Gotenberg 9 moved it to a stage: add {"op":"remediate","profile":"PDF/A-2b"} to 'stages'
      """

  Scenario: POST /forms/chromium/convert/url (Timezone, Locale and Device Scale Factor)
    Given I have a default Gotenberg container
    Given I have a static server
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/url" endpoint with the following form data and header(s):
      | url                       | {helper}/html/testdata/emulation-html/index.html | field  |
      | timezone                  | Asia/Tokyo                                       | field  |
      | locale                    | de-DE                                            | field  |
      | deviceScaleFactor         | 3                                                | field  |
      | Gotenberg-Output-Filename | foo                                              | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF should have the following content at page 1:
      """
      Time: 1.1.1970, 09:00:00
      """
    Then the "foo.pdf" PDF should have the following content at page 1:
      """
      Language: de-DE
      """
    Then the "foo.pdf" PDF should have the following content at page 1:
      """
      Ratio: 3
      """

  Scenario: POST /forms/chromium/convert/url (Bad Request)
    Given I have a default Gotenberg container
    Given I have a static server
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/url" endpoint with the following form data and header(s):
      | singlePage                    | foo | field |
      | paperWidth                    | foo | field |
      | paperHeight                   | foo | field |
      | marginTop                     | foo | field |
      | marginBottom                  | foo | field |
      | marginLeft                    | foo | field |
      | marginRight                   | foo | field |
      | preferCssPageSize             | foo | field |
      | nativeBookmarks               | foo | field |
      | nativeTaggedPdf               | foo | field |
      | printBackground               | foo | field |
      | omitBackground                | foo | field |
      | landscape                     | foo | field |
      | scale                         | foo | field |
      | waitDelay                     | foo | field |
      | emulatedMediaType             | foo | field |
      | failOnHttpStatusCodes         | foo | field |
      | failOnResourceHttpStatusCodes | foo | field |
      | failOnResourceLoadingFailed   | foo | field |
      | failOnConsoleExceptions       | foo | field |
      | failOnConsoleMessageTypes     | foo | field |
      | skipNetworkIdleEvent          | foo | field |
      | skipNetworkAlmostIdleEvent    | foo | field |
    Then the response status code should be 400
    Then the response header "Content-Type" should be "text/plain; charset=UTF-8"
    Then the response body should contain the following line(s):
      """
      Invalid form data:
      form field 'skipNetworkIdleEvent' is invalid (got 'foo'
      form field 'skipNetworkAlmostIdleEvent' is invalid (got 'foo'
      form field 'failOnHttpStatusCodes' is invalid (got 'foo'
      form field 'failOnResourceHttpStatusCodes' is invalid (got 'foo'
      form field 'failOnResourceLoadingFailed' is invalid (got 'foo'
      form field 'failOnConsoleExceptions' is invalid (got 'foo'
      form field 'failOnConsoleMessageTypes' is invalid (got 'foo'
      form field 'waitDelay' is invalid (got 'foo'
      form field 'emulatedMediaType' is invalid (got 'foo', want screen or print)
      form field 'omitBackground' is invalid (got 'foo'
      form field 'landscape' is invalid (got 'foo'
      form field 'printBackground' is invalid (got 'foo'
      form field 'scale' is invalid (got 'foo'
      form field 'singlePage' is invalid (got 'foo'
      form field 'paperWidth' is invalid (got 'foo'
      form field 'paperHeight' is invalid (got 'foo'
      form field 'marginTop' is invalid (got 'foo'
      form field 'marginBottom' is invalid (got 'foo'
      form field 'marginLeft' is invalid (got 'foo'
      form field 'marginRight' is invalid (got 'foo'
      form field 'preferCssPageSize' is invalid (got 'foo'
      form field 'nativeBookmarks' is invalid (got 'foo'
      form field 'nativeTaggedPdf' is invalid (got 'foo'
      form field 'url' is required
      """
    Given I have a static server
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/url" endpoint with the following form data and header(s):
      | url            | {helper}/html/testdata/page-1-html/index.html | field |
      | omitBackground | true                                          | field |
    Then the response status code should be 400
    Then the response header "Content-Type" should be "text/plain; charset=UTF-8"
    Then the response body should match string:
      """
      omitBackground requires printBackground set to true
      """
    # Does not seems to happen on amd architectures anymore since Chromium 137.
    # See: https://github.com/gotenberg/gotenberg/actions/runs/15384321883/job/43280184372.
    #    Given I have a static server
    #    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/url" endpoint with the following form data and header(s):
    #      | url          | {helper}/html/testdata/page-1-html/index.html | field |
    #      | paperWidth   | 0                                                                   | field |
    #      | paperHeight  | 0                                                                   | field |
    #      | marginTop    | 1000000                                                             | field |
    #      | marginBottom | 1000000                                                             | field |
    #      | marginLeft   | 1000000                                                             | field |
    #      | marginRight  | 1000000                                                             | field |
    #    Then the response status code should be 400
    #    Then the response header "Content-Type" should be "text/plain; charset=UTF-8"
    #    Then the response body should match string:
    #      """
    #      Chromium refused the page setup; check the paper size and 'scale', and that the margins leave room on the page
    #      """
    Given I have a static server
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/url" endpoint with the following form data and header(s):
      | url         | {helper}/html/testdata/page-1-html/index.html | field |
      | nativePages | foo                                           | field |
    Then the response status code should be 400
    Then the response header "Content-Type" should be "text/plain; charset=UTF-8"
    Then the response body should match string:
      """
      Chromium cannot read the pages 'foo' of the form field 'nativePages'; valid values look like '1-4', '2' or '1,3,5-7'
      """
    Given I have a static server
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/url" endpoint with the following form data and header(s):
      | url         | {helper}/html/testdata/page-1-html/index.html | field |
      | nativePages | 2-3                                           | field |
    Then the response status code should be 400
    Then the response header "Content-Type" should be "text/plain; charset=UTF-8"
    Then the response body should match string:
      """
      The pages '2-3' of the form field 'nativePages' exceed the page count
      """
    Given I have a static server
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/url" endpoint with the following form data and header(s):
      | url               | {helper}/html/testdata/page-1-html/index.html | field |
      | waitForExpression | undefined                                     | field |
    Then the response status code should be 400
    Then the response header "Content-Type" should be "text/plain; charset=UTF-8"
    Then the response body should match string:
      """
      The expression 'undefined' (waitForExpression) returned an exception or undefined
      """
    Given I have a static server
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/url" endpoint with the following form data and header(s):
      | url     | {helper}/html/testdata/page-1-html/index.html | field |
      | cookies | foo                                           | field |
    Then the response status code should be 400
    Then the response header "Content-Type" should be "text/plain; charset=UTF-8"
    Then the response body should match string:
      """
      Invalid form data: form field 'cookies' is invalid (got 'foo', want a JSON array such as [{"name":"session","value":"abc","domain":"example.com"}]: invalid character 'o' in literal false (expecting 'a'))
      """
    Given I have a static server
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/url" endpoint with the following form data and header(s):
      | url     | {helper}/html/testdata/page-1-html/index.html | field |
      | cookies | [{"name":"yummy_cookie","value":"choco"}]     | field |
    Then the response status code should be 400
    Then the response header "Content-Type" should be "text/plain; charset=UTF-8"
    Then the response body should match string:
      """
      Invalid form data: form field 'cookies' is invalid (got '[{"name":"yummy_cookie","value":"choco"}]', cookie 0 must have its name, value and domain set)
      """
    Given I have a static server
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/url" endpoint with the following form data and header(s):
      | url              | {helper}/html/testdata/page-1-html/index.html | field |
      | extraHttpHeaders | foo                                           | field |
    Then the response status code should be 400
    Then the response header "Content-Type" should be "text/plain; charset=UTF-8"
    Then the response body should match string:
      """
      Invalid form data: form field 'extraHttpHeaders' is invalid (got 'foo', want a JSON object of strings such as {"X-Header":"value"}: invalid character 'o' in literal false (expecting 'a'))
      """
    Given I have a static server
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/url" endpoint with the following form data and header(s):
      | url              | {helper}/html/testdata/page-1-html/index.html | field |
      | extraHttpHeaders | {"foo":"bar;scope;;"}                         | field |
    Then the response status code should be 400
    Then the response header "Content-Type" should be "text/plain; charset=UTF-8"
    Then the response body should match string:
      """
      Invalid form data: form field 'extraHttpHeaders' is invalid (got '{"foo":"bar;scope;;"}', invalid scope 'scope' for header 'foo': provide a regex pattern after 'scope=')
      """
    Given I have a static server
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/url" endpoint with the following form data and header(s):
      | url              | {helper}/html/testdata/page-1-html/index.html | field |
      | extraHttpHeaders | {"foo":"bar;scope=*."}                        | field |
    Then the response status code should be 400
    Then the response header "Content-Type" should be "text/plain; charset=UTF-8"
    Then the response body should match string:
      """
      Invalid form data: form field 'extraHttpHeaders' is invalid (got '{"foo":"bar;scope=*."}', invalid scope regex pattern for header 'foo': error parsing regexp: missing argument to repetition operator in `*.`)
      """
    Given I have a static server
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/url" endpoint with the following form data and header(s):
      | url                   | {helper}/html/testdata/page-1-html/index.html | field |
      | emulatedMediaFeatures | foo                                           | field |
    Then the response status code should be 400
    Then the response header "Content-Type" should be "text/plain; charset=UTF-8"
    Then the response body should match string:
      """
      Invalid form data: form field 'emulatedMediaFeatures' is invalid (got 'foo', want a JSON object of media features, such as {"prefers-color-scheme":"dark"})
      """
    Given I have a static server
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/url" endpoint with the following form data and header(s):
      | url    | {helper}/html/testdata/page-1-html/index.html | field |
      | stages | foo                                           | field |
    Then the response status code should be 400
    Then the response header "Content-Type" should be "text/plain; charset=UTF-8"
    Then the response body should match string:
      """
      Invalid form data: form field 'stages' is invalid: stages must be a JSON array of objects: invalid character 'o' in literal false (expecting 'a')
      """
    Given I have a static server
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/url" endpoint with the following form data and header(s):
      | url    | {helper}/html/testdata/page-1-html/index.html | field |
      | stages | [{"op":"shred"}]                              | field |
    Then the response status code should be 400
    Then the response header "Content-Type" should be "text/plain; charset=UTF-8"
    Then the response body should match string:
      """
      Invalid form data: form field 'stages' is invalid: stage 0: unknown operation "shred"; the operations are attach, autotag, clear-metadata, compose, convert-colors, decrypt, delete, detach, encrypt, extract-attachments, extract-text, flatten-form, flatten-transparency, insert, merge, optimize, redact, remediate, render, rotate, select, set-bookmarks, set-form, set-metadata, sign, split, stamp-image, stamp-pdf, stamp-text, timestamp
      """
    Given I have a static server
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/url" endpoint with the following form data and header(s):
      | url    | {helper}/html/testdata/page-1-html/index.html | field |
      | stages | [{"op":"split"}]                              | field |
    Then the response status code should be 400
    Then the response header "Content-Type" should be "text/plain; charset=UTF-8"
    Then the response body should match string:
      """
      Invalid form data: form field 'stages' is invalid: stage 0: split: set "every" or "ranges"
      """
    Given I have a static server
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/url" endpoint with the following form data and header(s):
      | url    | {helper}/html/testdata/page-1-html/index.html | field |
      | stages | [{"op":"remediate","profile":"foo"}]          | field |
    Then the response status code should be 400
    Then the response header "Content-Type" should be "text/plain; charset=UTF-8"
    Then the response body should contain string:
      """
      Invalid form data: form field 'stages' is invalid: stage 0: remediate: "profile" must be one of
      """
    Given I have a static server
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/url" endpoint with the following form data and header(s):
      | url    | {helper}/html/testdata/page-1-html/index.html                        | field |
      | stages | [{"op":"remediate","profile":"PDF/A-2b"},{"op":"rotate","angle":90}] | field |
    Then the response status code should be 400
    Then the response header "Content-Type" should be "text/plain; charset=UTF-8"
    Then the response body should match string:
      """
      Invalid form data: form field 'stages' is invalid: stage 1: "rotate" cannot follow "remediate": only encrypt, optimize, sign, timestamp, render, extract-attachments and extract-text may
      """
    Given I have a static server
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/url" endpoint with the following form data and header(s):
      | url                       | {helper}/html/testdata/page-1-html/index.html | field  |
      | stages                    | [{"op":"rotate","angle":90,"pages":"5"}]      | field  |
      | Gotenberg-Output-Filename | foo                                           | header |
    Then the response status code should be 400
    Then the response header "Content-Type" should be "text/plain; charset=UTF-8"
    Then the response body should contain string:
      """
      Stage 'rotate' failed on 'foo.pdf':
      """

  @pdf-attach
  Scenario: POST /foo/forms/chromium/convert/url (Attach)
    Given I have a default Gotenberg container
    Given I have a static server
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/url" endpoint with the following form data and header(s):
      | url                       | {helper}/html/testdata/page-1-html/index.html                               | field  |
      | files                     | testdata/embed_1.xml                                                        | file   |
      | files                     | testdata/embed_2.xml                                                        | file   |
      | stages                    | [{"op":"attach","file":"embed_1.xml"},{"op":"attach","file":"embed_2.xml"}] | field  |
      | Gotenberg-Output-Filename | foo                                                                         | header |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "application/pdf"
    Then there should be 1 PDF(s) in the response
    Then there should be the following file(s) in the webhook request:
      | foo.pdf |
    Then the response PDF(s) should have the "embed_1.xml" file embedded
    Then the response PDF(s) should have the "embed_2.xml" file embedded

  Scenario: POST /forms/chromium/convert/url (Routes Disabled)
    Given I have a Gotenberg container with the following environment variable(s):
      | CHROMIUM_DISABLE_ROUTES | true |
    Given I have a static server
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/url" endpoint with the following form data and header(s):
      | url | {helper}/html/testdata/page-1-html/index.html | field |
    Then the response status code should be 404

  Scenario: POST /forms/chromium/convert/url (Gotenberg Trace)
    Given I have a default Gotenberg container
    Given I have a static server
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/url" endpoint with the following form data and header(s):
      | url             | {helper}/html/testdata/page-1-html/index.html | field  |
      | Gotenberg-Trace | forms_chromium_convert_url                    | header |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "application/pdf"
    Then the response header "Gotenberg-Trace" should be "forms_chromium_convert_url"
    Then the Gotenberg container should log the following entries:
      | "correlation_id":"forms_chromium_convert_url" |

  @webhook
  Scenario: POST /forms/chromium/convert/url (Webhook)
    Given I have a default Gotenberg container
    Given I have a webhook server
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/url" endpoint with the following form data and header(s):
      | url                          | {helper}/html/testdata/page-1-html/index.html | field  |
      | Gotenberg-Output-Filename    | foo                                           | header |
      | Gotenberg-Webhook-Url        | {helper}/webhook                              | header |
      | Gotenberg-Webhook-Events-Url | {helper}/webhook/events                       | header |
    Then the response status code should be 204
    When I wait for the asynchronous request to the webhook
    Then the webhook request header "Content-Type" should be "application/pdf"
    Then there should be 1 PDF(s) in the webhook request
    Then there should be the following file(s) in the webhook request:
      | foo.pdf |
    Then the "foo.pdf" PDF should have 1 page(s)
    Then the "foo.pdf" PDF should have the following content at page 1:
      """
      Page 1
      """

  Scenario: POST /foo/forms/chromium/convert/url (Root Path)
    Given I have a Gotenberg container with the following environment variable(s):
      | API_ENABLE_DEBUG_ROUTE | true  |
      | API_ROOT_PATH          | /foo/ |
    Given I have a static server
    When I make a "POST" request to Gotenberg at the "/foo/forms/chromium/convert/url" endpoint with the following form data and header(s):
      | url | {helper}/html/testdata/page-1-html/index.html | field |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "application/pdf"
