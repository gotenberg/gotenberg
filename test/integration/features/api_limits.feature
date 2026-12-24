@api-limits
Feature: API limits

  Scenario: Body Limit
    Given I have a Gotenberg container with the following environment variable(s):
      | API_BODY_LIMIT | 1KB |
    When I make a "POST" request to Gotenberg at the "/forms/pdf/flatten-form" endpoint with the following form data and header(s):
      | files | testdata/page_1.pdf | file |
    Then the response status code should be 413
    Then the response body should contain string:
      """
      KB, over the size limit of 1KB, which counts its files, what its archives unpack to and what downloadFrom fetches. Raise it with --api-body-limit (API_BODY_LIMIT), or send a smaller request.
      """

  # A waitDelay longer than the timeout answers 400 up front, so the page
  # itself has to outlast the timeout.
  Scenario: Request Timeout
    Given I have a Gotenberg container with the following environment variable(s):
      | API_TIMEOUT | 5s |
    Given I have a static server
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/url" endpoint with the following form data and header(s):
      | url | {helper}/slow | field |
    Then the response status code should be 503
    Then the response body should match string:
      """
      The request exceeded the time limit of 5s. Increase it with --api-timeout (API_TIMEOUT), or reduce the workload.
      """

  # A page that never stops sending requests holds its conversion past the
  # timeout: the client still gets an answer, even under a short timeout.
  Scenario: Request Timeout Of A Page That Never Stops
    Given I have a Gotenberg container with the following environment variable(s):
      | API_TIMEOUT        | 3s                 |
      | CHROMIUM_DENY_LIST | ^http://192\\.0\\. |
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files             | testdata/canary-flood-html/index.html | file  |
      | waitForExpression | window.never === true                 | field |
    Then the response status code should be 503
    Then the response body should contain string:
      """
      the time limit of 3s. Increase it with --api-timeout (API_TIMEOUT)
      """

  Scenario: Download From Entries
    Given I have a Gotenberg container with the following environment variable(s):
      | API_DOWNLOAD_FROM_MAX_ENTRIES | 1 |
    When I make a "POST" request to Gotenberg at the "/forms/pdf/merge" endpoint with the following form data and header(s):
      | downloadFrom | [{"url":"http://localhost/1.pdf"},{"url":"http://localhost/2.pdf"}] | field |
    Then the response status code should be 400
    Then the response body should contain string:
      """
      (more than 1 entries); send fewer, or raise the limit with --api-download-from-max-entries (API_DOWNLOAD_FROM_MAX_ENTRIES)
      """

  Scenario: Values Without A Limit
    Given I have a Gotenberg container with the following environment variable(s):
      | API_BODY_LIMIT             | none |
      | CHROMIUM_MAX_QUEUE_SIZE    | none |
      | LIBREOFFICE_MAX_QUEUE_SIZE | none |
      | LIBREOFFICE_MAX_MEMORY     | auto |
      | CHROMIUM_MAX_CONCURRENCY   | auto |
    When I make a "POST" request to Gotenberg at the "/forms/pdf/flatten-form" endpoint with the following form data and header(s):
      | files | testdata/page_1.pdf | file |
    Then the response status code should be 200

  # A value to be refused by the next major version works, with a warning.
  Scenario: Values Phased Out
    Given I have a Gotenberg container with the following environment variable(s):
      | PDF_MAX_IMAGE_PIXELS       | 0  |
      | LIBREOFFICE_MAX_QUEUE_SIZE | -1 |
    When I make a "POST" request to Gotenberg at the "/forms/pdf/flatten-form" endpoint with the following form data and header(s):
      | files | testdata/page_1.pdf | file |
    Then the response status code should be 200
    Then the Gotenberg container should log the following entries:
      | --pdf-max-image-pixels (PDF_MAX_IMAGE_PIXELS): 0 means the default, 100MP    |
      | --libreoffice-max-queue-size (LIBREOFFICE_MAX_QUEUE_SIZE): -1 means no limit |
