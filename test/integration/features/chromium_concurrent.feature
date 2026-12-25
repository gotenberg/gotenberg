@chromium
@chromium-concurrent
Feature: Chromium concurrent conversions

  Scenario: Concurrent HTML to PDF conversions with max concurrency 3
    Given I have a Gotenberg container with the following environment variable(s):
      | CHROMIUM_MAX_CONCURRENCY | 3 |
    When I make 3 concurrent "POST" requests to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files | testdata/page-1-html/index.html | file |
    Then all concurrent response status codes should be 200
    Then all concurrent responses should have 1 PDF(s)

  Scenario: Concurrent conversions exceeding restart-after limit
    Given I have a Gotenberg container with the following environment variable(s):
      | CHROMIUM_MAX_CONCURRENCY | 3 |
      | CHROMIUM_RESTART_AFTER   | 5 |
    When I make 10 concurrent "POST" requests to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files | testdata/page-1-html/index.html | file |
    Then all concurrent response status codes should be 200
    Then all concurrent responses should have 1 PDF(s)

  # The queue counts the conversion in flight, so while one holds its slot the
  # others are rejected instead of waiting.
  Scenario: Concurrent conversions exceeding the queue size
    Given I have a Gotenberg container with the following environment variable(s):
      | CHROMIUM_MAX_QUEUE_SIZE | 1 |
    When I make 3 concurrent "POST" requests to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files     | testdata/page-1-html/index.html | file  |
      | waitDelay | 3s                              | field |
    Then at least one concurrent response status code should be 429
    Then at least one concurrent response body should contain string:
      """
      , running ones included, and the limit is 1. Retry shortly, or raise the limit with --chromium-max-queue-size (CHROMIUM_MAX_QUEUE_SIZE).
      """

  Scenario: Conversions of pages that log thousands of console messages
    Given I have a Gotenberg container with the following environment variable(s):
      | API_TIMEOUT | 10s |
    When I make 3 concurrent "POST" requests to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files | testdata/chatty-html/index.html | file |
    Then all concurrent response status codes should be 200
    Then all concurrent responses should have 1 PDF(s)
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files                     | testdata/chatty-html/index.html | file   |
      | waitForSelector           | #late                           | field  |
      | Gotenberg-Output-Filename | foo                             | header |
    Then the response status code should be 200
    Then there should be 1 PDF(s) in the response
    Then the "foo.pdf" PDF should have the following content at page 1:
      """
      Late
      """

  Scenario: Concurrent screenshots of a large page
    Given I have a Gotenberg container with the following environment variable(s):
      | CHROMIUM_MAX_CONCURRENCY | 3 |
    When I make 3 concurrent "POST" requests to Gotenberg at the "/forms/chromium/screenshot/html" endpoint with the following form data and header(s):
      | files | testdata/large-image-html/index.html | file  |
      | width | 1600                                 | field |
    Then all concurrent response status codes should be 200
    When I make a "POST" request to Gotenberg at the "/forms/chromium/screenshot/html" endpoint with the following form data and header(s):
      | files                     | testdata/large-image-html/index.html | file   |
      | width                     | 1600                                 | field  |
      | Gotenberg-Output-Filename | foo                                  | header |
    Then the response status code should be 200
    Then the "foo.png" image pixel at 1590,2990 should be "#ff0000"
