@webhook
Feature: Webhook

  Scenario: Default
    Given I have a default Gotenberg container
    Given I have a webhook server
    When I make a "POST" request to Gotenberg at the "/forms/pdf/flatten-form" endpoint with the following form data and header(s):
      | files                        | testdata/page_1.pdf     | file   |
      | Gotenberg-Webhook-Url        | {helper}/webhook        | header |
      | Gotenberg-Webhook-Events-Url | {helper}/webhook/events | header |
    Then the response status code should be 204
    Then the response header "Gotenberg-Version" should be "{version}"
    When I wait for the asynchronous request to the webhook
    Then the webhook request header "Content-Type" should be "application/pdf"
    Then the webhook request header "Gotenberg-Version" should be "{version}"
    Then there should be 1 PDF(s) in the webhook request

  Scenario: Extra HTTP Headers
    Given I have a default Gotenberg container
    Given I have a webhook server
    When I make a "POST" request to Gotenberg at the "/forms/pdf/flatten-form" endpoint with the following form data and header(s):
      | files                                | testdata/page_1.pdf                            | file   |
      | Gotenberg-Webhook-Url                | {helper}/webhook                               | header |
      | Gotenberg-Webhook-Events-Url         | {helper}/webhook/events                        | header |
      | Gotenberg-Webhook-Extra-Http-Headers | {"X-Foo":"bar","Content-Disposition":"inline"} | header |
    Then the response status code should be 204
    When I wait for the asynchronous request to the webhook
    Then the webhook request header "Content-Type" should be "application/pdf"
    Then the webhook request header "X-Foo" should be "bar"
    # https://github.com/gotenberg/gotenberg/issues/1165
    Then the webhook request header "Content-Disposition" should be "inline"
    Then there should be 1 PDF(s) in the webhook request

  # A header name has no case.
  Scenario: Extra HTTP Headers In Lower Case
    Given I have a default Gotenberg container
    Given I have a webhook server
    When I make a "POST" request to Gotenberg at the "/forms/pdf/flatten-form" endpoint with the following form data and header(s):
      | files                                | testdata/page_1.pdf              | file   |
      | Gotenberg-Webhook-Url                | {helper}/webhook                 | header |
      | Gotenberg-Webhook-Events-Url         | {helper}/webhook/events          | header |
      | Gotenberg-Webhook-Extra-Http-Headers | {"content-disposition":"inline"} | header |
    Then the response status code should be 204
    When I wait for the asynchronous request to the webhook
    Then the webhook request header "Content-Disposition" should be "inline"
    Then there should be 1 PDF(s) in the webhook request

  # A scanned page reads as empty: the webhook gets an empty file, as a direct
  # request does.
  Scenario: Empty Output
    Given I have a default Gotenberg container
    Given I have a webhook server
    When I make a "POST" request to Gotenberg at the "/forms/pdf/extract-text" endpoint with the following form data and header(s):
      | files                        | testdata/scanned.pdf    | file   |
      | Gotenberg-Webhook-Url        | {helper}/webhook        | header |
      | Gotenberg-Webhook-Events-Url | {helper}/webhook/events | header |
    Then the response status code should be 204
    When I wait for the asynchronous request to the webhook
    Then the webhook request header "Content-Type" should contain "text/plain"
    Then the webhook request header "Content-Length" should be "0"
    Then there should be the following file(s) in the webhook request:
      | scanned.txt |
    Then the webhook event should match JSON:
      """
      {
        "event": "webhook.success",
        "correlationId": "ignore",
        "timestamp": "ignore"
      }
      """

  Scenario: Synchronous
    Given I have a Gotenberg container with the following environment variable(s):
      | WEBHOOK_ENABLE_SYNC_MODE | true |
    Given I have a webhook server
    When I make a "POST" request to Gotenberg at the "/forms/pdf/flatten-form" endpoint with the following form data and header(s):
      | files                        | testdata/page_1.pdf     | file   |
      | Gotenberg-Webhook-Url        | {helper}/webhook        | header |
      | Gotenberg-Webhook-Events-Url | {helper}/webhook/events | header |
    Then the response status code should be 204
    Then the webhook request header "Content-Type" should be "application/pdf"
    Then there should be 1 PDF(s) in the webhook request

  Scenario: Webhook Events URL (Success)
    Given I have a default Gotenberg container
    Given I have a webhook server
    When I make a "POST" request to Gotenberg at the "/forms/pdf/flatten-form" endpoint with the following form data and header(s):
      | files                        | testdata/page_1.pdf     | file   |
      | Gotenberg-Webhook-Url        | {helper}/webhook        | header |
      | Gotenberg-Webhook-Events-Url | {helper}/webhook/events | header |
    Then the response status code should be 204
    When I wait for the asynchronous request to the webhook
    Then the webhook request header "Content-Type" should be "application/pdf"
    Then there should be 1 PDF(s) in the webhook request
    Then the webhook event should match JSON:
      """
      {
        "event": "webhook.success",
        "correlationId": "ignore",
        "timestamp": "ignore"
      }
      """

  Scenario: Webhook Events URL (Synchronous)
    Given I have a Gotenberg container with the following environment variable(s):
      | WEBHOOK_ENABLE_SYNC_MODE | true |
    Given I have a webhook server
    When I make a "POST" request to Gotenberg at the "/forms/pdf/flatten-form" endpoint with the following form data and header(s):
      | files                        | testdata/page_1.pdf     | file   |
      | Gotenberg-Webhook-Url        | {helper}/webhook        | header |
      | Gotenberg-Webhook-Events-Url | {helper}/webhook/events | header |
    Then the response status code should be 204
    Then the webhook request header "Content-Type" should be "application/pdf"
    Then there should be 1 PDF(s) in the webhook request
    Then the webhook event should match JSON:
      """
      {
        "event": "webhook.success",
        "correlationId": "ignore",
        "timestamp": "ignore"
      }
      """

  # A failed conversion reaches the events URL as a webhook.error event.
  Scenario: Webhook Events URL (Error)
    Given I have a default Gotenberg container
    Given I have a webhook server
    When I make a "POST" request to Gotenberg at the "/forms/pdf/flatten-form" endpoint with the following form data and header(s):
      | Gotenberg-Webhook-Url        | {helper}/webhook        | header |
      | Gotenberg-Webhook-Events-Url | {helper}/webhook/events | header |
    Then the response status code should be 204
    Then the webhook event should match JSON:
      """
      {
        "event": "webhook.error",
        "correlationId": "ignore",
        "timestamp": "ignore",
        "error": {
          "status": 400,
          "message": "ignore"
        }
      }
      """

  # The access record holds the 204 alone: the failure has its own.
  Scenario: Failure Log
    Given I have a default Gotenberg container
    Given I have a webhook server
    When I make a "POST" request to Gotenberg at the "/forms/pdf/flatten-form" endpoint with the following form data and header(s):
      | Gotenberg-Webhook-Url        | {helper}/webhook        | header |
      | Gotenberg-Webhook-Events-Url | {helper}/webhook/events | header |
    Then the response status code should be 204
    Then the Gotenberg container should log the following entries:
      | "level":"warn","msg":"validate form data: |
      | "status":400                              |

  # An upload that fails for good says what the webhook URL answered, and after
  # how many attempts.
  Scenario: Webhook URL Failing Every Upload
    Given I have a webhook server
    Given I have a Gotenberg container with the following environment variable(s):
      | WEBHOOK_MAX_RETRY      | 2     |
      | WEBHOOK_RETRY_MIN_WAIT | 100ms |
      | WEBHOOK_RETRY_MAX_WAIT | 200ms |
    When I make a "POST" request to Gotenberg at the "/forms/pdf/flatten-form" endpoint with the following form data and header(s):
      | files                        | testdata/page_1.pdf      | file   |
      | Gotenberg-Webhook-Url        | {helper}/failing-webhook | header |
      | Gotenberg-Webhook-Events-Url | {helper}/webhook/events  | header |
    Then the response status code should be 204
    Then the webhook event should match JSON:
      """
      {
        "event": "webhook.error",
        "correlationId": "ignore",
        "timestamp": "ignore",
        "error": {
          "status": 500,
          "message": "The webhook URL answered 500 Internal Server Error after 3 attempts"
        }
      }
      """

  # A 301 or a 302 is followed without the file: the upload fails, even when the
  # URL it leads to answers 200.
  Scenario: Webhook URL Answering A Redirect
    Given I have a default Gotenberg container
    Given I have a webhook server
    When I make a "POST" request to Gotenberg at the "/forms/pdf/flatten-form" endpoint with the following form data and header(s):
      | files                        | testdata/page_1.pdf     | file   |
      | Gotenberg-Webhook-Url        | {helper}/moved-webhook  | header |
      | Gotenberg-Webhook-Events-Url | {helper}/webhook/events | header |
    Then the response status code should be 204
    Then the webhook event should match JSON:
      """
      {
        "event": "webhook.error",
        "correlationId": "ignore",
        "timestamp": "ignore",
        "error": {
          "status": 500,
          "message": "The webhook URL answered 301 Moved Permanently, a redirect that drops the file: use the final URL, or make this one answer 2xx, 307 or 308"
        }
      }
      """
    Then the helper server should NOT have received a canary request

  # A failed conversion in sync mode still answers 204: the outcome goes to the
  # events URL, as in async mode.
  Scenario: Webhook Events URL (Synchronous Error)
    Given I have a Gotenberg container with the following environment variable(s):
      | WEBHOOK_ENABLE_SYNC_MODE | true |
    Given I have a webhook server
    When I make a "POST" request to Gotenberg at the "/forms/pdf/flatten-form" endpoint with the following form data and header(s):
      | Gotenberg-Webhook-Url        | {helper}/webhook        | header |
      | Gotenberg-Webhook-Events-Url | {helper}/webhook/events | header |
    Then the response status code should be 204
    Then the webhook event should match JSON:
      """
      {
        "event": "webhook.error",
        "correlationId": "ignore",
        "timestamp": "ignore",
        "error": {
          "status": 400,
          "message": "ignore"
        }
      }
      """

  # Routes answering with JSON have no output file to deliver: the request is
  # refused up front, in sync mode as in async mode (see pdf_metadata.feature).
  Scenario: Route Without Output File (Synchronous)
    Given I have a Gotenberg container with the following environment variable(s):
      | WEBHOOK_ENABLE_SYNC_MODE | true |
    Given I have a webhook server
    When I make a "POST" request to Gotenberg at the "/forms/pdf/metadata" endpoint with the following form data and header(s):
      | files                        | testdata/page_1.pdf     | file   |
      | Gotenberg-Webhook-Url        | {helper}/webhook        | header |
      | Gotenberg-Webhook-Events-Url | {helper}/webhook/events | header |
    Then the response status code should be 400
    Then the response body should match string:
      """
      The 'Gotenberg-Webhook-Url' and 'Gotenberg-Webhook-Events-Url' headers do not apply to this route: it answers JSON directly, which a webhook cannot deliver. Send the request without them
      """

  # A graceful shutdown stops taking requests, then lets the asynchronous ones
  # deliver before the engines stop.
  Scenario: Graceful Shutdown With An Asynchronous Request In Flight
    Given I have a default Gotenberg container
    Given I have a webhook server
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files                        | testdata/page-1-html/index.html | file   |
      | waitDelay                    | 3s                              | field  |
      | Gotenberg-Webhook-Url        | {helper}/webhook                | header |
      | Gotenberg-Webhook-Events-Url | {helper}/webhook/events         | header |
    Then the response status code should be 204
    When I stop the Gotenberg container
    When I wait for the asynchronous request to the webhook
    Then the webhook request header "Content-Type" should be "application/pdf"
    Then there should be 1 PDF(s) in the webhook request
    Then the Gotenberg container should log the following entries:
      | "msg":"module stopped","logger":"gotenberg","module":"api"      |
      | "msg":"module stopped","logger":"gotenberg","module":"chromium" |

  Scenario: Webhook Method
    Given I have a default Gotenberg container
    Given I have a webhook server
    When I make a "POST" request to Gotenberg at the "/forms/pdf/flatten-form" endpoint with the following form data and header(s):
      | files                        | testdata/page_1.pdf     | file   |
      | Gotenberg-Webhook-Url        | {helper}/webhook        | header |
      | Gotenberg-Webhook-Events-Url | {helper}/webhook/events | header |
      | Gotenberg-Webhook-Method     | PUT                     | header |
    Then the response status code should be 204
    When I wait for the asynchronous request to the webhook
    Then the webhook request method should be "PUT"
    Then there should be 1 PDF(s) in the webhook request

  Scenario: Invalid Webhook Method
    Given I have a default Gotenberg container
    Given I have a webhook server
    When I make a "POST" request to Gotenberg at the "/forms/pdf/flatten-form" endpoint with the following form data and header(s):
      | files                        | testdata/page_1.pdf     | file   |
      | Gotenberg-Webhook-Url        | {helper}/webhook        | header |
      | Gotenberg-Webhook-Events-Url | {helper}/webhook/events | header |
      | Gotenberg-Webhook-Method     | GET                     | header |
    Then the response status code should be 400
    Then the response body should match string:
      """
      Invalid 'Gotenberg-Webhook-Method' header value: expected 'POST', 'PATCH' or 'PUT', but got 'GET'
      """

  Scenario: Invalid Webhook Extra HTTP Headers
    Given I have a default Gotenberg container
    Given I have a webhook server
    When I make a "POST" request to Gotenberg at the "/forms/pdf/flatten-form" endpoint with the following form data and header(s):
      | files                                | testdata/page_1.pdf     | file   |
      | Gotenberg-Webhook-Url                | {helper}/webhook        | header |
      | Gotenberg-Webhook-Events-Url         | {helper}/webhook/events | header |
      | Gotenberg-Webhook-Extra-Http-Headers | {"X-Foo":               | header |
    Then the response status code should be 400
    Then the response body should match string:
      """
      Invalid 'Gotenberg-Webhook-Extra-Http-Headers' header value: want a JSON object of strings such as {"X-Header":"value"}: unexpected end of JSON input
      """
    When I make a "POST" request to Gotenberg at the "/forms/pdf/flatten-form" endpoint with the following form data and header(s):
      | files                                | testdata/page_1.pdf     | file   |
      | Gotenberg-Webhook-Url                | {helper}/webhook        | header |
      | Gotenberg-Webhook-Events-Url         | {helper}/webhook/events | header |
      | Gotenberg-Webhook-Extra-Http-Headers | {"X-Foo":1}             | header |
    Then the response status code should be 400
    Then the response body should match string:
      """
      Invalid 'Gotenberg-Webhook-Extra-Http-Headers' header value: want a JSON object of strings such as {"X-Header":"value"}
      """

  # The outbound filter refuses a webhook URL the deny-list names, even when
  # the allow-list matches every URL. A refusal stays generic for the client,
  # and neither the output nor the event reaches the canaries.
  Scenario: Webhook URL In The Deny-List
    Given I have a webhook server
    Given I have a Gotenberg container with the following environment variable(s):
      | WEBHOOK_DENY_LIST | ^{helper}/canary/ |
    When I make a "POST" request to Gotenberg at the "/forms/pdf/flatten-form" endpoint with the following form data and header(s):
      | files                        | testdata/page_1.pdf     | file   |
      | Gotenberg-Webhook-Url        | {helper}/canary/webhook | header |
      | Gotenberg-Webhook-Events-Url | {helper}/canary/events  | header |
    Then the response status code should be 403
    Then the response body should match string:
      """
      Forbidden
      """
    Then the helper server should NOT have received a canary request

  # The helper server resolves to a non-public address: a private one on Linux,
  # 0.250.250.254 on Docker Desktop.
  Scenario: Webhook URL On A Private Address
    Given I have a webhook server
    Given I have a Gotenberg container with the following environment variable(s):
      | WEBHOOK_ALLOW_LIST       |      |
      | WEBHOOK_DENY_PRIVATE_IPS | true |
    When I make a "POST" request to Gotenberg at the "/forms/pdf/flatten-form" endpoint with the following form data and header(s):
      | files                        | testdata/page_1.pdf     | file   |
      | Gotenberg-Webhook-Url        | {helper}/canary/webhook | header |
      | Gotenberg-Webhook-Events-Url | {helper}/canary/events  | header |
    Then the response status code should be 403
    Then the response body should match string:
      """
      Forbidden
      """
    Then the helper server should NOT have received a canary request

  Scenario: Webhook URL On An Outbound-Denied Address
    Given I have a webhook server
    Given I have a Gotenberg container with the following environment variable(s):
      | WEBHOOK_ALLOW_LIST |         |
      | OUTBOUND_DENY      | private |
    When I make a "POST" request to Gotenberg at the "/forms/pdf/flatten-form" endpoint with the following form data and header(s):
      | files                        | testdata/page_1.pdf     | file   |
      | Gotenberg-Webhook-Url        | {helper}/canary/webhook | header |
      | Gotenberg-Webhook-Events-Url | {helper}/canary/events  | header |
    Then the response status code should be 403
    Then the response body should match string:
      """
      Forbidden
      """
    Then the helper server should NOT have received a canary request

  # The exception concerns the webhooks alone, on top of the shared rules.
  Scenario: Webhook URL On An Outbound-Excepted Host
    Given I have a webhook server
    Given I have a Gotenberg container with the following environment variable(s):
      | WEBHOOK_ALLOW_LIST           |                      |
      | OUTBOUND_DENY                | all                  |
      | WEBHOOK_OUTBOUND_DENY_EXCEPT | host.docker.internal |
    When I make a "POST" request to Gotenberg at the "/forms/pdf/flatten-form" endpoint with the following form data and header(s):
      | files                        | testdata/page_1.pdf     | file   |
      | Gotenberg-Webhook-Url        | {helper}/webhook        | header |
      | Gotenberg-Webhook-Events-Url | {helper}/webhook/events | header |
    Then the response status code should be 204
    When I wait for the asynchronous request to the webhook
    Then there should be 1 PDF(s) in the webhook request

  # A host that does not resolve is the client's mistake, and says nothing of
  # the filters. An allow-list match skips the lookup: none here.
  Scenario: Webhook URL With An Unresolvable Host
    Given I have a webhook server
    Given I have a Gotenberg container with the following environment variable(s):
      | WEBHOOK_ALLOW_LIST |  |
    When I make a "POST" request to Gotenberg at the "/forms/pdf/flatten-form" endpoint with the following form data and header(s):
      | files                        | testdata/page_1.pdf                   | file   |
      | Gotenberg-Webhook-Url        | http://storage.example.invalid/upload | header |
      | Gotenberg-Webhook-Events-Url | {helper}/webhook/events               | header |
    Then the response status code should be 400
    Then the response body should match string:
      """
      Invalid 'Gotenberg-Webhook-Url' header: the host 'storage.example.invalid' does not resolve
      """
    When I make a "POST" request to Gotenberg at the "/forms/pdf/flatten-form" endpoint with the following form data and header(s):
      | files                        | testdata/page_1.pdf                  | file   |
      | Gotenberg-Webhook-Url        | {helper}/webhook                     | header |
      | Gotenberg-Webhook-Events-Url | http://events.example.invalid/events | header |
    Then the response status code should be 400
    Then the response body should match string:
      """
      Invalid 'Gotenberg-Webhook-Events-Url' header: the host 'events.example.invalid' does not resolve
      """

  # Chromium needs file: and data: URLs to pass the outbound filter, so a
  # webhook URL must be checked for its scheme apart from it.
  Scenario: Webhook URL Without An HTTP Scheme
    Given I have a default Gotenberg container
    Given I have a webhook server
    When I make a "POST" request to Gotenberg at the "/forms/pdf/flatten-form" endpoint with the following form data and header(s):
      | files                        | testdata/page_1.pdf     | file   |
      | Gotenberg-Webhook-Url        | not a url               | header |
      | Gotenberg-Webhook-Events-Url | {helper}/webhook/events | header |
    Then the response status code should be 400
    Then the response body should match string:
      """
      Invalid 'Gotenberg-Webhook-Url' header: want an absolute URL with an http or https scheme and a host, such as https://example.com/upload
      """
    When I make a "POST" request to Gotenberg at the "/forms/pdf/flatten-form" endpoint with the following form data and header(s):
      | files                        | testdata/page_1.pdf     | file   |
      | Gotenberg-Webhook-Url        | javascript:alert(1)     | header |
      | Gotenberg-Webhook-Events-Url | {helper}/webhook/events | header |
    Then the response status code should be 400
    When I make a "POST" request to Gotenberg at the "/forms/pdf/flatten-form" endpoint with the following form data and header(s):
      | files                        | testdata/page_1.pdf | file   |
      | Gotenberg-Webhook-Url        | {helper}/webhook    | header |
      | Gotenberg-Webhook-Events-Url | ftp://x/y           | header |
    Then the response status code should be 400
    Then the response body should match string:
      """
      Invalid 'Gotenberg-Webhook-Events-Url' header: want an absolute URL with an http or https scheme and a host, such as https://example.com/upload
      """

  Scenario: Missing Webhook URL
    Given I have a default Gotenberg container
    Given I have a webhook server
    When I make a "POST" request to Gotenberg at the "/forms/pdf/flatten-form" endpoint with the following form data and header(s):
      | files                        | testdata/page_1.pdf     | file   |
      | Gotenberg-Webhook-Events-Url | {helper}/webhook/events | header |
    Then the response status code should be 400
    Then the response body should match string:
      """
      The 'Gotenberg-Webhook-Url' header is required with 'Gotenberg-Webhook-Events-Url'
      """

  Scenario: Missing Events URL
    Given I have a default Gotenberg container
    Given I have a webhook server
    When I make a "POST" request to Gotenberg at the "/forms/pdf/flatten-form" endpoint with the following form data and header(s):
      | files                 | testdata/page_1.pdf | file   |
      | Gotenberg-Webhook-Url | {helper}/webhook    | header |
    Then the response status code should be 400
    Then the response body should match string:
      """
      The 'Gotenberg-Webhook-Events-Url' header is required with 'Gotenberg-Webhook-Url'
      """

  Scenario: Asynchronous Trace Continuity
    Given I have a default Gotenberg container
    Given I have a webhook server
    When I make a "POST" request to Gotenberg at the "/forms/pdf/flatten-form" endpoint with the following form data and header(s):
      | files                        | testdata/page_1.pdf                                     | file   |
      | Gotenberg-Webhook-Url        | {helper}/webhook                                        | header |
      | Gotenberg-Webhook-Events-Url | {helper}/webhook/events                                 | header |
      | traceparent                  | 00-0af7651916cd43dd8448eb211c80319c-b7ad6b7169203331-01 | header |
    Then the response status code should be 204
    When I wait for the asynchronous request to the webhook
    Then the webhook request header "traceparent" should carry trace id "0af7651916cd43dd8448eb211c80319c"
