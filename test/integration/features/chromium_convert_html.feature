# TODO:
# 1. JavaScript disabled on some feature.

@chromium
@chromium-convert-html
Feature: /forms/chromium/convert/html

  Scenario: POST /forms/chromium/convert/html (Default)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files                     | testdata/page-1-html/index.html | file   |
      | Gotenberg-Output-Filename | foo                             | header |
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

  # Chromium's headless shell reads its hyphenation dictionaries next to its
  # binary. Without them, a word wider than its line stays whole.
  # See https://github.com/gotenberg/gotenberg/issues/1293.
  Scenario: POST /forms/chromium/convert/html (Hyphens)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files                     | testdata/hyphens-html/index.html | file   |
      | Gotenberg-Output-Filename | foo                              | header |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "application/pdf"
    Then the "foo.pdf" PDF should have 1 page(s)
    Then the "foo.pdf" PDF should have content matching "^\s*incom\S*\p{Pd}\s" at page 1

  Scenario: POST /forms/chromium/convert/html (Paper Size)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files                     | testdata/page-1-html/index.html | file   |
      | paperSize                 | A4                              | field  |
      | Gotenberg-Output-Filename | foo                             | header |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "application/pdf"
    Then the "foo.pdf" PDF first page should be 595.28x841.89 points

  Scenario: POST /forms/chromium/convert/html (Paper Size With Width Override)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files                     | testdata/page-1-html/index.html | file   |
      | paperSize                 | A4                              | field  |
      | paperWidth                | 100mm                           | field  |
      | Gotenberg-Output-Filename | foo                             | header |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "application/pdf"
    Then the "foo.pdf" PDF first page should be 283.46x841.89 points

  Scenario: POST /forms/chromium/convert/html (Single Page)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files                     | testdata/pages-12-html/index.html | file   |
      | Gotenberg-Output-Filename | foo                               | header |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "application/pdf"
    Then there should be 1 PDF(s) in the response
    Then there should be the following file(s) in the response:
      | foo.pdf |
    Then the "foo.pdf" PDF should have 12 page(s)
    Then the "foo.pdf" PDF should have the following content at page 1:
      """
      Page 1
      """
    Then the "foo.pdf" PDF should have the following content at page 12:
      """
      Page 12
      """
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files                     | testdata/pages-12-html/index.html | file   |
      | singlePage                | true                              | field  |
      | Gotenberg-Output-Filename | foo                               | header |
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
    # The page breaks of the document would start another page.
    Then the "foo.pdf" PDF should have the following content at page 1:
      """
      Page 12
      """

  # The print has other styles, a narrower width and other margins than the
  # screen: the page must be as tall as what is printed.
  Scenario: POST /forms/chromium/convert/html (Single Page Keeps All the Content)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files                     | testdata/single-page-html/index.html | file   |
      | singlePage                | true                                 | field  |
      | Gotenberg-Output-Filename | foo                                  | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF should have 1 page(s)
    Then the "foo.pdf" PDF should have the following content at page 1:
      """
      First line
      """
    Then the "foo.pdf" PDF should have the following content at page 1:
      """
      Paragraph 59
      """
    Then the "foo.pdf" PDF should have the following content at page 1:
      """
      Printed line
      """
    Then the "foo.pdf" PDF should have the following content at page 1:
      """
      Last line
      """
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files                     | testdata/single-page-html/index.html | file   |
      | singlePage                | true                                 | field  |
      | paperWidth                | 4                                    | field  |
      | Gotenberg-Output-Filename | foo                                  | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF should have 1 page(s)
    Then the "foo.pdf" PDF should have the following content at page 1:
      """
      First line
      """
    Then the "foo.pdf" PDF should have the following content at page 1:
      """
      Paragraph 59
      """
    Then the "foo.pdf" PDF should have the following content at page 1:
      """
      Printed line
      """
    Then the "foo.pdf" PDF should have the following content at page 1:
      """
      Last line
      """
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files                     | testdata/single-page-html/index.html | file   |
      | singlePage                | true                                 | field  |
      | marginLeft                | 3                                    | field  |
      | marginRight               | 3                                    | field  |
      | Gotenberg-Output-Filename | foo                                  | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF should have 1 page(s)
    Then the "foo.pdf" PDF should have the following content at page 1:
      """
      First line
      """
    Then the "foo.pdf" PDF should have the following content at page 1:
      """
      Paragraph 59
      """
    Then the "foo.pdf" PDF should have the following content at page 1:
      """
      Printed line
      """
    Then the "foo.pdf" PDF should have the following content at page 1:
      """
      Last line
      """
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files                     | testdata/single-page-html/index.html | file   |
      | singlePage                | true                                 | field  |
      | scale                     | 0.5                                  | field  |
      | Gotenberg-Output-Filename | foo                                  | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF should have 1 page(s)
    Then the "foo.pdf" PDF should have the following content at page 1:
      """
      First line
      """
    Then the "foo.pdf" PDF should have the following content at page 1:
      """
      Paragraph 59
      """
    Then the "foo.pdf" PDF should have the following content at page 1:
      """
      Printed line
      """
    Then the "foo.pdf" PDF should have the following content at page 1:
      """
      Last line
      """
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files                     | testdata/single-page-html/index.html | file   |
      | singlePage                | true                                 | field  |
      | scale                     | 2                                    | field  |
      | Gotenberg-Output-Filename | foo                                  | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF should have 1 page(s)
    Then the "foo.pdf" PDF should have the following content at page 1:
      """
      First line
      """
    Then the "foo.pdf" PDF should have the following content at page 1:
      """
      Paragraph 59
      """
    Then the "foo.pdf" PDF should have the following content at page 1:
      """
      Printed line
      """
    Then the "foo.pdf" PDF should have the following content at page 1:
      """
      Last line
      """
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files                     | testdata/single-page-html/index.html | file   |
      | singlePage                | true                                 | field  |
      | landscape                 | true                                 | field  |
      | Gotenberg-Output-Filename | foo                                  | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF should have 1 page(s)
    Then the "foo.pdf" PDF should have the following content at page 1:
      """
      First line
      """
    Then the "foo.pdf" PDF should have the following content at page 1:
      """
      Paragraph 59
      """
    Then the "foo.pdf" PDF should have the following content at page 1:
      """
      Printed line
      """
    Then the "foo.pdf" PDF should have the following content at page 1:
      """
      Last line
      """

  Scenario: POST /forms/chromium/convert/html (Single Page With a CSS Page Size)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files                     | testdata/single-page-css-size-html/index.html | file   |
      | singlePage                | true                                          | field  |
      | preferCssPageSize         | true                                          | field  |
      | Gotenberg-Output-Filename | foo                                           | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF should have 1 page(s)
    Then the "foo.pdf" PDF should have the following content at page 1:
      """
      First line
      """
    Then the "foo.pdf" PDF should have the following content at page 1:
      """
      Last line
      """

  Scenario: POST /forms/chromium/convert/html (Single Page Taller Than Any Page)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files                     | testdata/single-page-tall-html/index.html | file   |
      | singlePage                | true                                      | field  |
      | Gotenberg-Output-Filename | foo                                       | header |
    Then the response status code should be 200
    Then the response header "Gotenberg-Warnings" should be "single-page-split: the content does not fit on one page and the PDF has several; lower scale or split the document"
    Then the "foo.pdf" PDF should have 2 page(s)
    Then the "foo.pdf" PDF should have the following content at page 1:
      """
      First line
      """
    Then the "foo.pdf" PDF should have the following content at page 2:
      """
      Last line
      """

  # A wide table on one landscape page: the page must expand its width to the
  # content, so the rightmost column is not truncated and the page comes out
  # landscape instead of the narrow-tall strip the height-only expansion used
  # to produce. See https://github.com/gotenberg/gotenberg/issues/1390.
  Scenario: POST /forms/chromium/convert/html (Single Page Landscape)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files                     | testdata/wide-table-html/index.html | file   |
      | singlePage                | true                                | field  |
      | landscape                 | true                                | field  |
      | Gotenberg-Output-Filename | foo                                 | header |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "application/pdf"
    Then there should be 1 PDF(s) in the response
    Then the "foo.pdf" PDF should have 1 page(s)
    Then the "foo.pdf" PDF should be set to landscape orientation
    Then the "foo.pdf" PDF should have content matching "Column 12" at page 1

  Scenario: POST /forms/chromium/convert/html (Landscape)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files                     | testdata/page-1-html/index.html | file   |
      | Gotenberg-Output-Filename | foo                             | header |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "application/pdf"
    Then there should be 1 PDF(s) in the response
    Then there should be the following file(s) in the response:
      | foo.pdf |
    Then the "foo.pdf" PDF should NOT be set to landscape orientation
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files                     | testdata/page-1-html/index.html | file   |
      | landscape                 | true                            | field  |
      | Gotenberg-Output-Filename | foo                             | header |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "application/pdf"
    Then there should be 1 PDF(s) in the response
    Then there should be the following file(s) in the response:
      | foo.pdf |
    Then the "foo.pdf" PDF should be set to landscape orientation

  Scenario: POST /forms/chromium/convert/html (Native Page Ranges)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files                     | testdata/pages-12-html/index.html | file   |
      | nativePages               | 2-3                               | field  |
      | Gotenberg-Output-Filename | foo                               | header |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "application/pdf"
    Then there should be 1 PDF(s) in the response
    Then there should be the following file(s) in the response:
      | foo.pdf |
    Then the "foo.pdf" PDF should have 2 page(s)
    Then the "foo.pdf" PDF should have the following content at page 1:
      """
      Page 2
      """
    Then the "foo.pdf" PDF should have the following content at page 2:
      """
      Page 3
      """

  Scenario: POST /forms/chromium/convert/html (Header & Footer)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files                     | testdata/pages-12-html/index.html       | file   |
      | files                     | testdata/header-footer-html/header.html | file   |
      | files                     | testdata/header-footer-html/footer.html | file   |
      | Gotenberg-Output-Filename | foo                                     | header |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "application/pdf"
    Then there should be 1 PDF(s) in the response
    Then there should be the following file(s) in the response:
      | foo.pdf |
    Then the "foo.pdf" PDF should have 12 page(s)
    Then the "foo.pdf" PDF should have the following content at page 1:
      """
      Pages 12
      """
    Then the "foo.pdf" PDF should have the following content at page 1:
      """
      1 of 12
      """
    Then the "foo.pdf" PDF should have the following content at page 12:
      """
      Pages 12
      """
    Then the "foo.pdf" PDF should have the following content at page 12:
      """
      12 of 12
      """

  Scenario: POST /forms/chromium/convert/html (Wait Delay)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files                     | testdata/feature-rich-html/index.html | file   |
      | Gotenberg-Output-Filename | foo                                   | header |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "application/pdf"
    Then there should be 1 PDF(s) in the response
    Then there should be the following file(s) in the response:
      | foo.pdf |
    Then the "foo.pdf" PDF should have 1 page(s)
    Then the "foo.pdf" PDF should NOT have the following content at page 1:
      """
      Wait delay > 2 seconds or expression window globalVar === 'ready' returns true.
      """
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files                     | testdata/feature-rich-html/index.html | file   |
      | waitDelay                 | 2.5s                                  | field  |
      | Gotenberg-Output-Filename | foo                                   | header |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "application/pdf"
    Then there should be 1 PDF(s) in the response
    Then there should be the following file(s) in the response:
      | foo.pdf |
    Then the "foo.pdf" PDF should have 1 page(s)
    Then the "foo.pdf" PDF should have the following content at page 1:
      """
      Wait delay > 2 seconds or expression window globalVar === 'ready' returns true.
      """

  Scenario: POST /forms/chromium/convert/html (Wait For Expression)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files                     | testdata/feature-rich-html/index.html | file   |
      | Gotenberg-Output-Filename | foo                                   | header |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "application/pdf"
    Then there should be 1 PDF(s) in the response
    Then there should be the following file(s) in the response:
      | foo.pdf |
    Then the "foo.pdf" PDF should have 1 page(s)
    Then the "foo.pdf" PDF should NOT have the following content at page 1:
      """
      Wait delay > 2 seconds or expression window globalVar === 'ready' returns true.
      """
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files                     | testdata/feature-rich-html/index.html | file   |
      | waitForExpression         | window.globalVar === 'ready'          | field  |
      | Gotenberg-Output-Filename | foo                                   | header |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "application/pdf"
    Then there should be 1 PDF(s) in the response
    Then there should be the following file(s) in the response:
      | foo.pdf |
    Then the "foo.pdf" PDF should have 1 page(s)
    Then the "foo.pdf" PDF should have the following content at page 1:
      """
      Wait delay > 2 seconds or expression window globalVar === 'ready' returns true.
      """

  Scenario: POST /forms/chromium/convert/html (Wait Window Status)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files                     | testdata/feature-rich-html/index.html | file   |
      | waitForWindowStatus       | ready                                 | field  |
      | Gotenberg-Output-Filename | foo                                   | header |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "application/pdf"
    Then there should be 1 PDF(s) in the response
    Then there should be the following file(s) in the response:
      | foo.pdf |
    Then the "foo.pdf" PDF should have the following content at page 1:
      """
      Wait delay > 2 seconds or expression window globalVar === 'ready' returns true.
      """

  # A thenable (async) expression is awaited and its resolved value gates the
  # print. Without awaiting, the Promise object never evaluates to true and the
  # request would time out. See https://github.com/gotenberg/gotenberg/pull/1617.
  Scenario: POST /forms/chromium/convert/html (Wait For Thenable Expression)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files                     | testdata/feature-rich-html/index.html        | file   |
      | waitForExpression         | (async () => window.globalVar === 'ready')() | field  |
      | Gotenberg-Output-Filename | foo                                          | header |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "application/pdf"
    Then there should be 1 PDF(s) in the response
    Then there should be the following file(s) in the response:
      | foo.pdf |
    Then the "foo.pdf" PDF should have 1 page(s)
    Then the "foo.pdf" PDF should have the following content at page 1:
      """
      Wait delay > 2 seconds or expression window globalVar === 'ready' returns true.
      """

  Scenario: POST /forms/chromium/convert/html (rAF / ResizeObserver / IntersectionObserver fire with waitForExpression)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files                     | testdata/paint-callbacks-html/index.html       | file   |
      | waitForExpression         | !!document.body.getAttribute('data-pdf-ready') | field  |
      | Gotenberg-Output-Filename | foo                                            | header |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "application/pdf"
    Then there should be 1 PDF(s) in the response
    Then there should be the following file(s) in the response:
      | foo.pdf |
    Then the "foo.pdf" PDF should have the following content at page 1:
      """
      raf-fired
      """
    Then the "foo.pdf" PDF should have the following content at page 1:
      """
      ro-fired
      """
    Then the "foo.pdf" PDF should have the following content at page 1:
      """
      io-fired
      """

  Scenario: POST /forms/chromium/convert/html (rAF / ResizeObserver / IntersectionObserver fire with waitDelay and emulatedMediaType=print)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files                     | testdata/paint-callbacks-html/index.html | file   |
      | waitDelay                 | 3s                                       | field  |
      | emulatedMediaType         | print                                    | field  |
      | Gotenberg-Output-Filename | foo                                      | header |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "application/pdf"
    Then there should be 1 PDF(s) in the response
    Then there should be the following file(s) in the response:
      | foo.pdf |
    Then the "foo.pdf" PDF should have the following content at page 1:
      """
      raf-fired
      """
    Then the "foo.pdf" PDF should have the following content at page 1:
      """
      ro-fired
      """
    Then the "foo.pdf" PDF should have the following content at page 1:
      """
      io-fired
      """

  # A wait still running when the request runs out of time answers the API's
  # timeout status, naming the field and its value, a promise that never
  # settles included. A value that throws stays the client's error. Chromium
  # starts with the container: an on-demand start on a slow machine spends
  # the time limit before the wait begins.
  Scenario: POST /forms/chromium/convert/html (Wait Timeout)
    Given I have a Gotenberg container with the following environment variable(s):
      | API_TIMEOUT         | 5s   |
      | CHROMIUM_AUTO_START | true |
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files           | testdata/page-1-html/index.html | file  |
      | waitForSelector | #never                          | field |
    Then the response status code should be 503
    Then the response header "Content-Type" should be "text/plain; charset=UTF-8"
    Then the response body should match string:
      """
      The selector '#never' (waitForSelector) did not become visible within the time limit of 5s. Increase it with --api-timeout (API_TIMEOUT), or check the selector.
      """
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files             | testdata/page-1-html/index.html | file  |
      | waitForExpression | window.never === true           | field |
    Then the response status code should be 503
    Then the response header "Content-Type" should be "text/plain; charset=UTF-8"
    Then the response body should match string:
      """
      The expression 'window.never === true' (waitForExpression) did not become true within the time limit of 5s. Increase it with --api-timeout (API_TIMEOUT), or check the expression.
      """
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files             | testdata/page-1-html/index.html | file  |
      | waitForExpression | new Promise(() => {})           | field |
    Then the response status code should be 503
    Then the response header "Content-Type" should be "text/plain; charset=UTF-8"
    Then the response body should match string:
      """
      The expression 'new Promise(() => {})' (waitForExpression) did not become true within the time limit of 5s. Increase it with --api-timeout (API_TIMEOUT), or check the expression.
      """
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files               | testdata/page-1-html/index.html | file  |
      | waitForWindowStatus | never                           | field |
    Then the response status code should be 503
    Then the response header "Content-Type" should be "text/plain; charset=UTF-8"
    Then the response body should match string:
      """
      The window status 'never' (waitForWindowStatus) was not reached within the time limit of 5s. Increase it with --api-timeout (API_TIMEOUT), or check that the page sets it.
      """
    When I make a "POST" request to Gotenberg at the "/forms/chromium/screenshot/html" endpoint with the following form data and header(s):
      | files           | testdata/page-1-html/index.html | file  |
      | waitForSelector | #never                          | field |
    Then the response status code should be 503
    Then the response header "Content-Type" should be "text/plain; charset=UTF-8"
    Then the response body should match string:
      """
      The selector '#never' (waitForSelector) did not become visible within the time limit of 5s. Increase it with --api-timeout (API_TIMEOUT), or check the selector.
      """
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files             | testdata/page-1-html/index.html | file  |
      | waitForExpression | window.nope.x                   | field |
    Then the response status code should be 400
    Then the response body should match string:
      """
      The expression 'window.nope.x' (waitForExpression) returned an exception or undefined
      """

  Scenario: POST /forms/chromium/convert/html (Wait For Selector)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files                     | testdata/feature-rich-html/index.html | file   |
      | Gotenberg-Output-Filename | foo                                   | header |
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
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files                     | testdata/feature-rich-html/index.html | file   |
      | waitForSelector           | #wait-selector                        | field  |
      | Gotenberg-Output-Filename | foo                                   | header |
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

  Scenario: POST /forms/chromium/convert/html (Emulated Media Type)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files                     | testdata/feature-rich-html/index.html | file   |
      | Gotenberg-Output-Filename | foo                                   | header |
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
    Then the "foo.pdf" PDF should NOT have the following content at page 1:
      """
      Emulated media type is 'screen'.
      """
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files                     | testdata/feature-rich-html/index.html | file   |
      | emulatedMediaType         | print                                 | field  |
      | Gotenberg-Output-Filename | foo                                   | header |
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
    Then the "foo.pdf" PDF should NOT have the following content at page 1:
      """
      Emulated media type is 'screen'.
      """
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files                     | testdata/feature-rich-html/index.html | file   |
      | emulatedMediaType         | screen                                | field  |
      | Gotenberg-Output-Filename | foo                                   | header |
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
    Then the "foo.pdf" PDF should NOT have the following content at page 1:
      """
      Emulated media type is 'print'.
      """

  Scenario: POST /forms/chromium/convert/html (Emulated Media Features)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files                     | testdata/feature-rich-html/index.html | file   |
      | Gotenberg-Output-Filename | foo                                   | header |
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
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files                     | testdata/feature-rich-html/index.html | file   |
      | emulatedMediaFeatures     | {"prefers-reduced-motion":"reduce"}   | field  |
      | Gotenberg-Output-Filename | foo                                   | header |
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
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files                     | testdata/feature-rich-html/index.html | file   |
      | emulatedMediaType         | screen                                | field  |
      | emulatedMediaFeatures     | {"prefers-reduced-motion":"reduce"}   | field  |
      | Gotenberg-Output-Filename | foo                                   | header |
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
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files                     | testdata/feature-rich-html/index.html | file   |
      | emulatedMediaType         | print                                 | field  |
      | emulatedMediaFeatures     | {"prefers-reduced-motion":"reduce"}   | field  |
      | Gotenberg-Output-Filename | foo                                   | header |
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

  # Chromium 145 and 146 printed an element with a backdrop filter clipped to
  # a strip, dropping what it holds below. See
  # https://github.com/gotenberg/gotenberg/issues/1491.
  Scenario: POST /forms/chromium/convert/html (Backdrop Filter)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files                     | testdata/backdrop-filter-html/index.html | file   |
      | printBackground           | true                                     | field  |
      | preferCssPageSize         | true                                     | field  |
      | Gotenberg-Output-Filename | foo                                      | header |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "application/pdf"
    Then the "foo.pdf" PDF should have the following content at page 1:
      """
      Glass card
      """

  Scenario: POST /forms/chromium/convert/html (Default Allow / Deny Lists)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files | testdata/feature-rich-html/index.html | file |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "application/pdf"
    Then there should be 1 PDF(s) in the response
    Then the Gotenberg container should log the following entries:
      | "url":"file:///etc/passwd","rule":"deny-list" |

  # The DevTools Protocol messages carry URLs, cookies and header values
  # whole, so the debug level leaves them out unless an operator asks.
  Scenario: POST /forms/chromium/convert/html (DevTools Protocol messages stay out of the debug logs)
    Given I have a Gotenberg container with the following environment variable(s):
      | LOG_LEVEL | debug |
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files | testdata/page-1-html/index.html | file |
    Then the response status code should be 200
    Then the Gotenberg container should NOT log the following entries:
      | Page.printToPDF |

  Scenario: POST /forms/chromium/convert/html (--chromium-debug-protocol logs the DevTools Protocol messages)
    Given I have a Gotenberg container with the following environment variable(s):
      | LOG_LEVEL               | debug |
      | CHROMIUM_DEBUG_PROTOCOL | true  |
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files | testdata/page-1-html/index.html | file |
    Then the response status code should be 200
    Then the Gotenberg container should log the following entries:
      | Page.printToPDF                                                         |
      | --chromium-debug-protocol (CHROMIUM_DEBUG_PROTOCOL) logs every DevTools |

  # Chromium renders header.html and footer.html as print templates, apart
  # from the page, and loads none of their network resources: no image,
  # background, script, frame or fetch reaches the helper server, even with
  # no filter configured. The page's own canary scenarios prove that
  # Chromium reaches the helper server, and the rendered header proves that
  # the downloaded template is in use.
  Scenario: POST /forms/chromium/convert/html (Canary resources in the header and footer never leave)
    Given I have a static server
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files                     | testdata/page-1-html/index.html                                                                                                                               | file   |
      | downloadFrom              | [{"url":"{helper}/canary-page/testdata/canary-header-footer-html/header.html"},{"url":"{helper}/canary-page/testdata/canary-header-footer-html/footer.html"}] | field  |
      | marginTop                 | 1                                                                                                                                                             | field  |
      | marginBottom              | 1                                                                                                                                                             | field  |
      | Gotenberg-Output-Filename | foo                                                                                                                                                           | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF should have content matching "Canary header" at page 1, artifacts included
    Then the "foo.pdf" PDF should have content matching "Canary footer" at page 1, artifacts included
    Then the helper server should NOT have received a canary request

  # A style sheet a print template links fails the print instead of loading:
  # the request never reaches the helper server. @font-face behaves the same.
  Scenario: POST /forms/chromium/convert/html (Canary style sheet in the header fails the print, never leaves)
    Given I have a static server
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files        | testdata/page-1-html/index.html                                                     | file  |
      | downloadFrom | [{"url":"{helper}/canary-page/testdata/canary-header-stylesheet-html/header.html"}] | field |
    Then the response status code should be 400
    Then the response body should match string:
      """
      Chromium failed to print the PDF: it cannot load the style sheets, fonts or links of 'header.html'. Write the styles in a <style> tag, embed the fonts as data URIs, and remove the other <link> tags
      """
    Then the helper server should NOT have received a canary request

  # Chromium's headless shell reads no policy file. Gotenberg hands it the
  # certificates of the managed policies the image ships, through an NSS
  # database that certutil fills: a failure there stops the startup.
  Scenario: POST /forms/chromium/convert/html (Managed policies)
    Given I have a Gotenberg container with the following environment variable(s):
      | LOG_LEVEL | debug |
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files | testdata/page-1-html/index.html | file |
    Then the response status code should be 200
    Then the Gotenberg container should log the following entries:
      | hand Chromium 3 certificate(s) of the managed policies |

  # Gotenberg drives Chromium over --remote-debugging-pipe: Chromium opens no
  # DevTools port a page could reach.
  Scenario: POST /forms/chromium/convert/html (DevTools over a pipe, without a port)
    Given I have a Gotenberg container with the following environment variable(s):
      | LOG_LEVEL | debug |
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files | testdata/page-1-html/index.html | file |
    Then the response status code should be 200
    Then the Gotenberg container should log the following entries:
      | --remote-debugging-pipe |
    Then the Gotenberg container should NOT log the following entries:
      | --remote-debugging-port |
      | DevTools listening on   |

  # Workers are targets of their own, out of reach of the per-request file://
  # prefixes. With file access from files allowed, they stay locked out of
  # file:// URLs, while the page still reads the files of its own request.
  Scenario: POST /forms/chromium/convert/html (Workers cannot read files with file access from files allowed)
    Given I have a Gotenberg container with the following environment variable(s):
      | CHROMIUM_ALLOW_FILE_ACCESS_FROM_FILES | true |
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files                     | testdata/file-access-worker-html/index.html | file   |
      | files                     | testdata/file-access-worker-html/own.txt    | file   |
      | waitForExpression         | window.done === true                        | field  |
      | Gotenberg-Output-Filename | foo                                         | header |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "application/pdf"
    Then the "foo.pdf" PDF should have the following content at page 1:
      """
      page own file loaded
      """
    Then the "foo.pdf" PDF should have the following content at page 1:
      """
      dedicated parent BLOCKED
      """
    Then the "foo.pdf" PDF should have the following content at page 1:
      """
      dedicated passwd BLOCKED
      """
    Then the "foo.pdf" PDF should have the following content at page 1:
      """
      nested parent BLOCKED
      """
    Then the "foo.pdf" PDF should have the following content at page 1:
      """
      nested passwd BLOCKED
      """
    Then the "foo.pdf" PDF should have the following content at page 1:
      """
      shared parent BLOCKED
      """
    Then the "foo.pdf" PDF should have the following content at page 1:
      """
      shared passwd BLOCKED
      """
    Then the "foo.pdf" PDF should NOT have the following content at page 1:
      """
      READ
      """
    Then the "foo.pdf" PDF should NOT have the following content at page 1:
      """
      root:x:0:0
      """
    Then the "foo.pdf" PDF should NOT have the following content at page 1:
      """
      TIMEOUT
      """

  # Control for the WebSocket scenario below. An ordinary fetch to a loopback
  # address is surfaced as a Fetch.requestPaused event, so it is blocked by
  # CHROMIUM_DENY_PRIVATE_IPS and the block is logged. The allow-list is
  # cleared because a matching allow-list entry bypasses the IP-based check.
  @chromium-ssrf
  Scenario: POST /forms/chromium/convert/html (Fetch to a non-public address is filtered)
    Given I have a Gotenberg container with the following environment variable(s):
      | CHROMIUM_ALLOW_LIST       |      |
      | CHROMIUM_DENY_PRIVATE_IPS | true |
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files     | testdata/ssrf-fetch-html/index.html | file  |
      | waitDelay | 1s                                  | field |
    Then the response status code should be 200
    Then the Gotenberg container should log the following entries:
      | "url":"http://127.0.0.1:9999/ssrf-fetch","rule":"private-ip" |

  # A WebSocket handshake is never surfaced as a Fetch.requestPaused event, so
  # it escapes the filter in listenForEventRequestPaused. The page opens
  # WebSockets to two non-public addresses (loopback and the link-local cloud
  # metadata IP). listenForEventWebSocketCreated logs each disallowed handshake
  # with its full ws:// URL (detection), and the pinning proxy severs the
  # connection now that the implicit loopback bypass is removed (enforcement).
  @chromium-ssrf
  Scenario: POST /forms/chromium/convert/html (WebSocket to a non-public address is filtered)
    Given I have a Gotenberg container with the following environment variable(s):
      | CHROMIUM_ALLOW_LIST       |      |
      | CHROMIUM_DENY_PRIVATE_IPS | true |
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files     | testdata/ssrf-websocket-html/index.html | file  |
      | waitDelay | 1s                                      | field |
    Then the response status code should be 200
    Then the Gotenberg container should log the following entries:
      | 'ws://127.0.0.1:9999/ssrf-websocket' targets a non-public address |
      | CONNECT blocked for '127.0.0.1:9999'                              |

  # A Web Worker is a separate CDP target, so its WebSocket handshake is not
  # observed by listenForEventWebSocketCreated. Enforcement must not depend on
  # that listener: the pinning proxy sees the handshake and severs it whatever
  # the originating context. Only the proxy's block is asserted, since no
  # detection log is produced for the worker target.
  @chromium-ssrf
  Scenario: POST /forms/chromium/convert/html (WebSocket from a Web Worker is filtered)
    Given I have a Gotenberg container with the following environment variable(s):
      | CHROMIUM_ALLOW_LIST       |      |
      | CHROMIUM_DENY_PRIVATE_IPS | true |
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files     | testdata/ssrf-websocket-worker-html/index.html | file  |
      | waitDelay | 1s                                             | field |
    Then the response status code should be 200
    Then the Gotenberg container should log the following entries:
      | CONNECT blocked for '127.0.0.1:9999' |

  # WebRTC sends UDP packets, which no proxy sees. The page throws as soon as
  # Chromium opens a UDP port for a peer, and waits for the end of the
  # gathering: a silent page did run.
  @chromium-ssrf
  Scenario: POST /forms/chromium/convert/html (WebRTC opens no UDP port)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files                   | testdata/webrtc-html/index.html | file  |
      | waitForExpression       | window.gathered === true        | field |
      | failOnConsoleExceptions | true                            | field |
    Then the response status code should be 200
    Then there should be 1 PDF(s) in the response

  # Host-resolver rules used to turn the pinning proxy off, and with it the
  # only layer that refuses a WebSocket handshake: even an unrelated rule left
  # the private-IP policy logging the handshake without blocking it. The
  # pinning proxy now applies the rules itself and stays on.
  @chromium-ssrf
  Scenario: POST /forms/chromium/convert/html (WebSocket to a non-public address is filtered with host-resolver rules)
    Given I have a Gotenberg container with the following environment variable(s):
      | CHROMIUM_ALLOW_LIST          |                                 |
      | CHROMIUM_DENY_PRIVATE_IPS    | true                            |
      | CHROMIUM_HOST_RESOLVER_RULES | MAP unrelated.invalid 127.0.0.1 |
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files     | testdata/ssrf-websocket-html/index.html | file  |
      | waitDelay | 1s                                      | field |
    Then the response status code should be 200
    Then the Gotenberg container should log the following entries:
      | 'ws://127.0.0.1:9999/ssrf-websocket' targets a non-public address |
      | CONNECT blocked for '127.0.0.1:9999'                              |

  @chromium-ssrf
  Scenario: POST /forms/chromium/convert/html (WebSocket from a Web Worker is filtered with host-resolver rules)
    Given I have a Gotenberg container with the following environment variable(s):
      | CHROMIUM_ALLOW_LIST          |                                 |
      | CHROMIUM_DENY_PRIVATE_IPS    | true                            |
      | CHROMIUM_HOST_RESOLVER_RULES | MAP unrelated.invalid 127.0.0.1 |
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files     | testdata/ssrf-websocket-worker-html/index.html | file  |
      | waitDelay | 1s                                             | field |
    Then the response status code should be 200
    Then the Gotenberg container should log the following entries:
      | CONNECT blocked for '127.0.0.1:9999' |

  # wss:// (TLS) handshakes tunnel through the proxy via CONNECT, the same path
  # as ws://, and must be filtered identically.
  @chromium-ssrf
  Scenario: POST /forms/chromium/convert/html (Secure WebSocket to a non-public address is filtered)
    Given I have a Gotenberg container with the following environment variable(s):
      | CHROMIUM_ALLOW_LIST       |      |
      | CHROMIUM_DENY_PRIVATE_IPS | true |
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files     | testdata/ssrf-websocket-tls-html/index.html | file  |
      | waitDelay | 1s                                          | field |
    Then the response status code should be 200
    Then the Gotenberg container should log the following entries:
      | 'wss://127.0.0.1:9999/wss-test' targets a non-public address |
      | CONNECT blocked for '127.0.0.1:9999'                         |

  # An allow-list is enforced on its own, without the IP-class flags. Chromium
  # skips the proxy for loopback and link-local destinations unless told
  # otherwise, so a WebSocket the allow-list rejects must still reach the
  # pinning proxy to be severed.
  @chromium-ssrf
  Scenario: POST /forms/chromium/convert/html (WebSocket not in the allow-list is filtered)
    Given I have a Gotenberg container with the following environment variable(s):
      | CHROMIUM_ALLOW_LIST | ^file:///tmp/.* |
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files     | testdata/ssrf-websocket-html/index.html | file  |
      | waitDelay | 1s                                      | field |
    Then the response status code should be 200
    Then the Gotenberg container should log the following entries:
      | 'ws://127.0.0.1:9999/ssrf-websocket' does not match any expression from the allowed list |
      | CONNECT blocked for '127.0.0.1:9999'                                                     |

  # The pinning proxy sees only the host and port of a CONNECT tunnel, so it
  # matches the deny-list against the root URL of every scheme a tunnel may
  # carry. A rule anchored on the wss:// scheme and terminated on "host/"
  # therefore severs the tunnel.
  @chromium-ssrf
  Scenario: POST /forms/chromium/convert/html (WebSocket denied by a scheme-anchored rule is filtered)
    Given I have a Gotenberg container with the following environment variable(s):
      | CHROMIUM_DENY_LIST | ^wss://127\\.0\\.0\\.1:9999/ |
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files     | testdata/ssrf-websocket-tls-html/index.html | file  |
      | waitDelay | 1s                                          | field |
    Then the response status code should be 200
    Then the Gotenberg container should log the following entries:
      | 'wss://127.0.0.1:9999/' matches the expression from the denied list |
      | CONNECT blocked for '127.0.0.1:9999'                                |

  # A rule that names a path cannot match a tunnel, so the proxy would admit
  # it. The handshake cannot be aborted through CDP either, so the conversion
  # fails with a generic 403 instead.
  @chromium-ssrf
  Scenario: POST /forms/chromium/convert/html (WebSocket denied by a path rule fails the conversion)
    Given I have a Gotenberg container with the following environment variable(s):
      | CHROMIUM_DENY_LIST | ^wss://127\\.0\\.0\\.1:9999/wss-test |
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files     | testdata/ssrf-websocket-tls-html/index.html | file  |
      | waitDelay | 1s                                          | field |
    Then the response status code should be 403
    Then the response header "Content-Type" should be "text/plain; charset=UTF-8"
    Then the response body should match string:
      """
      Forbidden
      """
    Then the Gotenberg container should log the following entries:
      | 'wss://127.0.0.1:9999/wss-test' matches the expression from the denied list |

  # --chromium-proxy-server replaces the pinning proxy, the only layer that
  # severs a WebSocket handshake. The handshake cannot be aborted through CDP,
  # so a WebSocket the policy refuses fails the conversion with a generic 403.
  @chromium-ssrf
  Scenario: POST /forms/chromium/convert/html (WebSocket to a non-public address fails the conversion with a proxy server)
    Given I have a Gotenberg container with the following environment variable(s):
      | CHROMIUM_ALLOW_LIST       |                       |
      | CHROMIUM_DENY_PRIVATE_IPS | true                  |
      | CHROMIUM_PROXY_SERVER     | http://127.0.0.1:9998 |
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files     | testdata/ssrf-websocket-html/index.html | file  |
      | waitDelay | 1s                                      | field |
    Then the response status code should be 403
    Then the response header "Content-Type" should be "text/plain; charset=UTF-8"
    Then the response body should match string:
      """
      Forbidden
      """
    Then the Gotenberg container should log the following entries:
      | 'ws://127.0.0.1:9999/ssrf-websocket' targets a non-public address |

  # The helper server stands for the proxy of --chromium-proxy-server, which
  # replaces the pinning proxy: the filters of the page alone see the requests.
  # Control for the scenario below: the iframes load, whatever their sandbox or
  # their site, and no popup opens.
  @chromium-ssrf
  Scenario: POST /forms/chromium/convert/html (Canary in iframes loads when no filter refuses it, and no popup opens)
    Given I have a static server
    Given I have a Gotenberg container with the following environment variable(s):
      | CHROMIUM_PROXY_SERVER | {helper} |
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files     | testdata/canary-frames-html/index.html | file  |
      | waitDelay | 2s                                     | field |
    Then the response status code should be 200
    Then the helper server should have received the following canary request(s):
      | sandboxed  |
      | inline     |
      | cross-site |
      | removed    |
      | worker     |

  # The headless shell prints an iframe of another process blank.
  Scenario: POST /forms/chromium/convert/html (Remote Iframe)
    Given I have a static server
    Given I have a Gotenberg container with the following environment variable(s):
      | CHROMIUM_PROXY_SERVER | {helper} |
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files                     | testdata/remote-frame-html/index.html | file   |
      | Gotenberg-Output-Filename | foo                                   | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF should have the following content at page 1:
      """
      Remote frame
      """

  # A script leads the page to a refused address: Chromium would print its own
  # error page.
  @chromium-ssrf
  Scenario: POST /forms/chromium/convert/html (Page that leaves for a refused address)
    Given I have a static server
    Given I have a Gotenberg container with the following environment variable(s):
      | CHROMIUM_PROXY_SERVER | {helper}                               |
      | CHROMIUM_DENY_LIST    | ^http://192\\.0\\.2\\.\\d:8080/canary/ |
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files | testdata/canary-navigate-html/index.html | file |
    Then the response status code should be 403
    Then the response body should match string:
      """
      Forbidden
      """
    Then the helper server should NOT have received a canary request

  # An iframe with a process of its own, a popup, and what a page, its workers or
  # an iframe it removes request as they close are out of reach of the filters of
  # the page alone.
  @chromium-ssrf
  Scenario: POST /forms/chromium/convert/html (Canary in iframes and popups never leaves)
    Given I have a static server
    Given I have a Gotenberg container with the following environment variable(s):
      | CHROMIUM_PROXY_SERVER | {helper}                               |
      | CHROMIUM_DENY_LIST    | ^http://192\\.0\\.2\\.\\d:8080/canary/ |
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files     | testdata/canary-frames-html/index.html | file  |
      | waitDelay | 2s                                     | field |
    Then the response status code should be 200
    Then the helper server should NOT have received a canary request

  # The filters of a page in an endless loop, and of its iframe in another, hold
  # until both are gone.
  @chromium-ssrf
  Scenario: POST /forms/chromium/convert/html (Canary in a page stuck in an endless loop never leaves)
    Given I have a static server
    Given I have a Gotenberg container with the following environment variable(s):
      | API_TIMEOUT           | 5s                                     |
      | LOG_LEVEL             | debug                                  |
      | CHROMIUM_AUTO_START   | true                                   |
      | CHROMIUM_PROXY_SERVER | {helper}                               |
      | CHROMIUM_DENY_LIST    | ^http://192\\.0\\.2\\.\\d:8080/canary/ |
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files | testdata/canary-stuck-html/index.html | file |
    Then the response status code should be 503
    Then the helper server should NOT have received a canary request

  # Chromium does not end the processes of a page on ppc64le: Gotenberg kills it
  # there, once the page has had its time to close.
  @chromium-ssrf
  @except-ppc64le
  Scenario: POST /forms/chromium/convert/html (Page stuck in an endless loop closes at once)
    Given I have a static server
    Given I have a Gotenberg container with the following environment variable(s):
      | API_TIMEOUT           | 5s                                     |
      | LOG_LEVEL             | debug                                  |
      | CHROMIUM_AUTO_START   | true                                   |
      | CHROMIUM_PROXY_SERVER | {helper}                               |
      | CHROMIUM_DENY_LIST    | ^http://192\\.0\\.2\\.\\d:8080/canary/ |
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files | testdata/canary-stuck-html/index.html | file |
    Then the response status code should be 503
    Then the Gotenberg container should log the following entries:
      | the tab is slow to close, end its processes |
    Then the Gotenberg container should NOT log the following entries:
      | block the requests of a closing tab: context deadline exceeded |
      | close tab:                                                     |

  # A page that never stops sending requests cannot close. Chromium goes before
  # the filters of the page do, and serves the next conversion. The webhook event
  # tells when the page is gone.
  @chromium-ssrf
  Scenario: POST /forms/chromium/convert/html (Canary in a page that never stops sending never leaves)
    Given I have a webhook server
    Given I have a Gotenberg container with the following environment variable(s):
      | API_TIMEOUT           | 15s                                    |
      | CHROMIUM_AUTO_START   | true                                   |
      | CHROMIUM_PROXY_SERVER | {helper}                               |
      | CHROMIUM_DENY_LIST    | ^http://192\\.0\\.2\\.\\d:8080/canary/ |
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files                        | testdata/canary-flood-html/index.html | file   |
      | waitForExpression            | window.never === true                 | field  |
      | Gotenberg-Webhook-Url        | {helper}/webhook                      | header |
      | Gotenberg-Webhook-Events-Url | {helper}/webhook/events               | header |
    Then the response status code should be 204
    Then the webhook event should match JSON:
      """
      {
        "event": "webhook.error",
        "correlationId": "ignore",
        "timestamp": "ignore",
        "error": {
          "status": 503,
          "message": "ignore"
        }
      }
      """
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files | testdata/page-1-html/index.html | file |
    Then the response status code should be 200
    Then the helper server should NOT have received a canary request

  # An iframe with a process of its own follows the page: no script of it runs.
  @chromium-ssrf
  Scenario: POST /forms/chromium/convert/html (Canary in iframes never leaves with JavaScript disabled)
    Given I have a static server
    Given I have a Gotenberg container with the following environment variable(s):
      | CHROMIUM_PROXY_SERVER       | {helper} |
      | CHROMIUM_DISABLE_JAVASCRIPT | true     |
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files | testdata/canary-frames-html/index.html | file |
    Then the response status code should be 200
    Then the helper server should NOT have received a canary request

  # The files uploaded with a request answer to no outbound rule: the page
  # renders whole with everything denied, and its fetch is refused.
  @chromium-ssrf
  Scenario: POST /forms/chromium/convert/html (Everything outbound denied)
    Given I have a Gotenberg container with the following environment variable(s):
      | CHROMIUM_ALLOW_LIST |     |
      | OUTBOUND_DENY       | all |
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files     | testdata/ssrf-fetch-html/index.html | file  |
      | waitDelay | 1s                                  | field |
    Then the response status code should be 200
    Then there should be 1 PDF(s) in the response
    Then the Gotenberg container should log the following entries:
      | "url":"http://127.0.0.1:9999/ssrf-fetch","rule":"outbound-deny","value":"all" |

  @chromium-ssrf
  Scenario: POST /forms/chromium/convert/html (WebSocket to an outbound-denied range is filtered)
    Given I have a Gotenberg container with the following environment variable(s):
      | CHROMIUM_ALLOW_LIST    |             |
      | CHROMIUM_OUTBOUND_DENY | 127.0.0.0/8 |
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files     | testdata/ssrf-websocket-html/index.html | file  |
      | waitDelay | 1s                                      | field |
    Then the response status code should be 200
    Then the Gotenberg container should log the following entries:
      | 'ws://127.0.0.1:9999/ssrf-websocket' targets 127.0.0.1, denied by the outbound rule '127.0.0.0/8' |
      | CONNECT blocked for '127.0.0.1:9999'                                                              |

  @chromium-ssrf
  Scenario: POST /forms/chromium/convert/html (WebSocket from a Web Worker to an outbound-denied address is filtered)
    Given I have a Gotenberg container with the following environment variable(s):
      | CHROMIUM_ALLOW_LIST |         |
      | OUTBOUND_DENY       | private |
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files     | testdata/ssrf-websocket-worker-html/index.html | file  |
      | waitDelay | 1s                                             | field |
    Then the response status code should be 200
    Then the Gotenberg container should log the following entries:
      | CONNECT blocked for '127.0.0.1:9999' |

  # EventSource issues an ordinary HTTP GET, so unlike a WebSocket it IS surfaced
  # as a fetch.EventRequestPaused and blocked by listenForEventRequestPaused.
  @chromium-ssrf
  Scenario: POST /forms/chromium/convert/html (EventSource to a non-public address is filtered)
    Given I have a Gotenberg container with the following environment variable(s):
      | CHROMIUM_ALLOW_LIST       |      |
      | CHROMIUM_DENY_PRIVATE_IPS | true |
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files     | testdata/ssrf-eventsource-html/index.html | file  |
      | waitDelay | 1s                                        | field |
    Then the response status code should be 200
    Then the Gotenberg container should log the following entries:
      | "url":"http://127.0.0.1:9999/sse","rule":"private-ip" |

  Scenario: POST /forms/chromium/convert/html (Request does not match the allowed list)
    Given I have a Gotenberg container with the following environment variable(s):
      | CHROMIUM_ALLOW_LIST | ^file:///tmp.* |
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files | testdata/feature-rich-html/index.html | file |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "application/pdf"
    Then there should be 1 PDF(s) in the response
    Then the Gotenberg container should log the following entries:
      | "url":"file:///etc/passwd","rule":"allow-list" |

  Scenario: POST /forms/chromium/convert/html (JavaScript Enabled)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files                     | testdata/feature-rich-html/index.html | file   |
      | Gotenberg-Output-Filename | foo                                   | header |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "application/pdf"
    Then there should be 1 PDF(s) in the response
    Then there should be the following file(s) in the response:
      | foo.pdf |
    Then the "foo.pdf" PDF should have 1 page(s)
    Then the "foo.pdf" PDF should have the following content at page 1:
      """
      JavaScript is enabled.
      """

  Scenario: POST /forms/chromium/convert/html (JavaScript Disabled)
    Given I have a Gotenberg container with the following environment variable(s):
      | CHROMIUM_DISABLE_JAVASCRIPT | true |
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files                     | testdata/feature-rich-html/index.html | file   |
      | Gotenberg-Output-Filename | foo                                   | header |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "application/pdf"
    Then there should be 1 PDF(s) in the response
    Then there should be the following file(s) in the response:
      | foo.pdf |
    Then the "foo.pdf" PDF should have 1 page(s)
    Then the "foo.pdf" PDF should NOT have the following content at page 1:
      """
      JavaScript is enabled.
      """

  # Chromium names the lifecycle event networkAlmostIdle; waiting for it must
  # not run out the time limit.
  Scenario: POST /forms/chromium/convert/html (Network Almost Idle)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files                      | testdata/page-1-html/index.html | file  |
      | skipNetworkAlmostIdleEvent | false                           | field |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "application/pdf"
    Then there should be 1 PDF(s) in the response

  # A sub-resource the outbound filters block is left out of the page without
  # failing the request: a warn record names it, without its query, and the
  # rule, with the request's correlation ID.
  Scenario: POST /forms/chromium/convert/html (Blocked Sub-resource Is Logged)
    Given I have a Gotenberg container with the following environment variable(s):
      | CHROMIUM_DENY_LIST | ^https://gotenberg\\.dev/.* |
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files           | testdata/blocked-resource-html/index.html | file   |
      | Gotenberg-Trace | blocked-resource                          | header |
    Then the response status code should be 200
    Then the Gotenberg container should log the following entries:
      | "msg":"outbound request blocked by the Chromium filters","log_type":"application","correlation_id":"blocked-resource" |
      | "url":"https://gotenberg.dev/img/logo.png","rule":"deny-list"                                                         |
    Then the Gotenberg container should NOT log the following entries:
      | token=secret |

  # The page the route writes is Gotenberg's own: an allow-list, or a deny-list
  # of file URLs, governs what the page loads, not the page itself.
  Scenario: POST /forms/chromium/convert/html (Allow-List Governs Sub-resources Only)
    Given I have a Gotenberg container with the following environment variable(s):
      | CHROMIUM_ALLOW_LIST | ^https?://internal\\.example/ |
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files           | testdata/html-with-asset/index.html | file   |
      | files           | testdata/html-with-asset/image.png  | file   |
      | Gotenberg-Trace | allow-list-page                     | header |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "application/pdf"
    Then the Gotenberg container should log the following entries:
      | "msg":"outbound request blocked by the Chromium filters","log_type":"application","correlation_id":"allow-list-page" |
      | /image.png","rule":"allow-list"                                                                                      |

  Scenario: POST /forms/chromium/convert/html (File Deny-List Governs Sub-resources Only)
    Given I have a Gotenberg container with the following environment variable(s):
      | CHROMIUM_DENY_LIST | ^file:.* |
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files           | testdata/html-with-asset/index.html | file   |
      | files           | testdata/html-with-asset/image.png  | file   |
      | Gotenberg-Trace | deny-list-page                      | header |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "application/pdf"
    Then the Gotenberg container should log the following entries:
      | "msg":"outbound request blocked by the Chromium filters","log_type":"application","correlation_id":"deny-list-page" |
      | /image.png","rule":"deny-list"                                                                                      |

  Scenario: POST /forms/chromium/convert/html (Fail On Resource HTTP Status Codes)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files                         | testdata/feature-rich-html/index.html | file  |
      | failOnResourceHttpStatusCodes | [499,599]                             | field |
      | skipNetworkIdleEvent          | false                                 | field |
    Then the response status code should be 409
    Then the response header "Content-Type" should be "text/plain; charset=UTF-8"
    Then the response body should match string:
      """
      Invalid HTTP status code from resources:
      http://localhost:3000/no-such-stylesheet.css - 404: Not Found
      """

  Scenario: POST /forms/chromium/convert/html (Fail On Resource HTTP Status Codes - Ignore Domains)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files                           | testdata/feature-rich-html/index.html | file  |
      | failOnResourceHttpStatusCodes   | [499,599]                             | field |
      | ignoreResourceHttpStatusDomains | ["localhost"]                         | field |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "application/pdf"
    Then there should be 1 PDF(s) in the response

  # Through the pinning proxy, an unreachable resource must still fail the
  # conversion. The proxy resets the connection instead of answering 502, which
  # Chromium would treat as an ordinary HTTP error.
  Scenario: POST /forms/chromium/convert/html (Fail On Resource Loading Failed through the pinning proxy)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files                       | testdata/feature-rich-html/index.html | file  |
      | failOnResourceLoadingFailed | true                                  | field |
    Then the response status code should be 409
    Then the response body should contain string:
      """
      resource Stylesheet http://localhost:100/style.css: net::ERR_CONNECTION_RESET
      """

  Scenario: POST /forms/chromium/convert/html (Fail On Resource Loading Failed)
    # A configured allow-list routes loopback through the pinning proxy, which
    # reports a refused connection as a reset. See the scenario below.
    Given I have a Gotenberg container with the following environment variable(s):
      | CHROMIUM_ALLOW_LIST |  |
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files                       | testdata/feature-rich-html/index.html | file  |
      | failOnResourceLoadingFailed | true                                  | field |
    Then the response status code should be 409
    Then the response header "Content-Type" should be "text/plain; charset=UTF-8"
    Then the response body should contain string:
      """
      Chromium failed to load resources
      """
    Then the response body should contain string:
      """
      resource Stylesheet http://localhost:100/style.css: net::ERR_CONNECTION_REFUSED
      """
    Then the response body should contain string:
      """
      resource Stylesheet: net::ERR_FILE_NOT_FOUND
      """

  # The URL filter resolves the host itself, so a failed lookup must still
  # surface as Chromium's own name resolution error.
  Scenario: POST /forms/chromium/convert/html (Fail On Resource Loading Failed with an unresolvable host)
    Given I have a Gotenberg container with the following environment variable(s):
      | CHROMIUM_ALLOW_LIST |  |
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files                       | testdata/unresolvable-resource-html/index.html | file  |
      | failOnResourceLoadingFailed | true                                           | field |
    Then the response status code should be 409
    Then the response body should contain string:
      """
      resource Stylesheet https://gotenberg.invalid/style.css: net::ERR_NAME_NOT_RESOLVED
      """

  # Only the failed load from the ignored domain is left out: the local file,
  # which has no domain, still fails the conversion.
  Scenario: POST /forms/chromium/convert/html (Fail On Resource Loading Failed - Ignore Domains)
    Given I have a Gotenberg container with the following environment variable(s):
      | CHROMIUM_ALLOW_LIST |  |
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files                              | testdata/feature-rich-html/index.html | file  |
      | failOnResourceLoadingFailed        | true                                  | field |
      | ignoreResourceLoadingFailedDomains | ["localhost"]                         | field |
    Then the response status code should be 409
    Then the response body should match string:
      """
      Chromium failed to load resources: resource Stylesheet: net::ERR_FILE_NOT_FOUND
      """

  Scenario: POST /forms/chromium/convert/html (Fail On Console Exceptions)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files                   | testdata/feature-rich-html/index.html | file  |
      | failOnConsoleExceptions | true                                  | field |
    Then the response status code should be 409
    Then the response header "Content-Type" should be "text/plain; charset=UTF-8"
    Then the response body should contain string:
      """
      Chromium console exceptions
      """
    Then the response body should contain string:
      """
      Error: Exception 1
      """
    Then the response body should contain string:
      """
      Error: Exception 2
      """

  Scenario: POST /forms/chromium/convert/html (Fail On Console Message Types)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files                     | testdata/feature-rich-html/index.html | file  |
      | failOnConsoleMessageTypes | ["error","warning"]                   | field |
    Then the response status code should be 409
    Then the response header "Content-Type" should be "text/plain; charset=UTF-8"
    Then the response body should match string:
      """
      Chromium console messages:
      [warning] a warning message
      [error] an error message
      """

  Scenario: POST /forms/chromium/convert/html (Fail On Console Message Types - Unknown Type)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files                     | testdata/feature-rich-html/index.html | file  |
      | failOnConsoleMessageTypes | ["warn"]                              | field |
    Then the response status code should be 400
    Then the response header "Content-Type" should be "text/plain; charset=UTF-8"
    Then the response body should match string:
      """
      Invalid form data: form field 'failOnConsoleMessageTypes' is invalid (got '["warn"]', want a JSON array of log, debug, info, warning, error or assert)
      """

  Scenario: POST /forms/chromium/convert/html (Document Outline)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files                     | testdata/page-outline-html/index.html | file   |
      | nativeBookmarks           | true                                  | field  |
      | Gotenberg-Output-Filename | foo                                   | header |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "application/pdf"
    Then there should be 1 PDF(s) in the response
    # nativeTaggedPdf is left unset, yet the outline must still be embedded:
    # Gotenberg enables tagged PDF automatically because Chromium derives the
    # outline from the structure tree. See issue #1579.
    Then the "foo.pdf" PDF should have a document outline
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files                     | testdata/page-outline-html/index.html | file   |
      | Gotenberg-Output-Filename | bar                                   | header |
    Then the response status code should be 200
    Then the "bar.pdf" PDF should NOT have a document outline

  # A field the route does not read answers 400, and a Gotenberg 8 one says what
  # replaced it.
  Scenario: POST /forms/chromium/convert/html (Unknown Form Fields)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files     | testdata/page-1-html/index.html | file  |
      | landscpae | true                            | field |
      | pdfa      | PDF/A-3b                        | field |
    Then the response status code should be 400
    Then the response header "Content-Type" should be "text/plain; charset=UTF-8"
    Then the response body should match string:
      """
      Invalid form data: form field 'landscpae' is unknown to this route; did you mean 'landscape'?
      form field 'pdfa' is unknown to this route; Gotenberg 9 moved it to a stage: add {"op":"remediate","profile":"PDF/A-3b"} to 'stages'
      """

  # Ignoring the field would drop the encryption and still answer 200.
  Scenario: POST /forms/chromium/convert/html (Stages Sent As A File)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files  | testdata/page-1-html/index.html | file |
      | stages | testdata/page-1-html/index.html | file |
    Then the response status code should be 400
    Then the response body should match string:
      """
      Invalid form data: form field 'stages' arrived as a file; send it as text, without a filename
      """

  # Chromium leaves a request whose header it refuses paused: without an
  # answer of its own, the conversion waits until its time limit.
  Scenario: POST /forms/chromium/convert/html (Refused Extra HTTP Headers)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files            | testdata/page-1-html/index.html | file  |
      | extraHttpHeaders | {"Host":"example.com"}          | field |
    Then the response status code should be 400
    Then the response body should match string:
      """
      Invalid form data: form field 'extraHttpHeaders' is invalid: Chromium refused the header 'Host'; check the characters of its name and value, or remove it if Chromium sets it itself, such as Host or Content-Length
      """
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files            | testdata/page-1-html/index.html | file  |
      | extraHttpHeaders | {"bad name":"v"}                | field |
    Then the response status code should be 400
    Then the response body should contain string:
      """
      Chromium refused the header 'bad name'
      """

  # Chromium answers a generic error for these, so Gotenberg names the field.
  Scenario: POST /forms/chromium/convert/html (Out Of Range Values)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files      | testdata/page-1-html/index.html | file  |
      | scale      | 3                               | field |
      | marginTop  | -1cm                            | field |
      | paperWidth | -8.5in                          | field |
    Then the response status code should be 400
    Then the response header "Content-Type" should be "text/plain; charset=UTF-8"
    Then the response body should match string:
      """
      Invalid form data: form field 'scale' is invalid (got '3', want a number from 0.1 to 2)
      form field 'paperWidth' is invalid (got '-8.5in', want a length of 0 or more)
      form field 'marginTop' is invalid (got '-1cm', want a length of 0 or more)
      """
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files | testdata/page-1-html/index.html | file  |
      | scale | 0.05                            | field |
    Then the response status code should be 400
    Then the response body should match string:
      """
      Invalid form data: form field 'scale' is invalid (got '0.05', want a number from 0.1 to 2)
      """

  # A wait that cannot end before the request times out would hold the
  # connection for the whole limit and answer a 503 naming nothing.
  Scenario: POST /forms/chromium/convert/html (Wait Delay Beyond The Timeout)
    Given I have a Gotenberg container with the following environment variable(s):
      | API_TIMEOUT | 5s |
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files     | testdata/page-1-html/index.html | file  |
      | waitDelay | 10s                             | field |
    Then the response status code should be 400
    Then the response body should match string:
      """
      Invalid form data: form field 'waitDelay' is invalid (got '10s', must be shorter than the API timeout of 5s: raise --api-timeout (API_TIMEOUT) or lower the delay)
      """

  # A script sizes its chart to the window: another size reflows the PDF.
  Scenario: POST /forms/chromium/convert/html (Window at Load)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files                     | testdata/screenshot-viewport-at-load-html/index.html | file   |
      | Gotenberg-Output-Filename | foo                                                  | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF should have the following content at page 1:
      """
      viewport: 780x437
      """

  Scenario: POST /forms/chromium/convert/html (Timezone, Locale and Device Scale Factor)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files                     | testdata/emulation-html/index.html | file   |
      | timezone                  | Asia/Tokyo                         | field  |
      | locale                    | de-DE                              | field  |
      | deviceScaleFactor         | 3                                  | field  |
      | Gotenberg-Output-Filename | foo                                | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF should have the following content at page 1:
      """
      Time: 1.1.1970, 09:00:00
      """
    Then the "foo.pdf" PDF should have the following content at page 1:
      """
      Number: 1.234,5
      """
    Then the "foo.pdf" PDF should have the following content at page 1:
      """
      Language: de-DE
      """
    Then the "foo.pdf" PDF should have the following content at page 1:
      """
      Ratio: 3
      """
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files                     | testdata/emulation-html/index.html | file   |
      | Gotenberg-Output-Filename | foo                                | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF should have the following content at page 1:
      """
      Number: 1,234.5
      """
    Then the "foo.pdf" PDF should have the following content at page 1:
      """
      Language: en-US
      """
    Then the "foo.pdf" PDF should have the following content at page 1:
      """
      Ratio: 1
      """

  Scenario: POST /forms/chromium/convert/html (Emulated Media Features at Load)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files                     | testdata/emulation-html/index.html | file   |
      | emulatedMediaFeatures     | {"prefers-color-scheme":"dark"}    | field  |
      | Gotenberg-Output-Filename | foo                                | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF should have the following content at page 1:
      """
      Dark: true
      """

  Scenario: POST /forms/chromium/convert/html (Invalid Timezone, Locale and Device Scale Factor)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files                     | testdata/emulation-html/index.html | file   |
      | timezone                  | Mars/Olympus                       | field  |
      | locale                    | de_DE                              | field  |
      | deviceScaleFactor         | 11                                 | field  |
      | Gotenberg-Output-Filename | foo                                | header |
    Then the response status code should be 400
    Then the response body should match string:
      """
      Invalid form data: form field 'timezone' is invalid (got 'Mars/Olympus', want an IANA time zone name, such as Europe/Paris or UTC)
      form field 'locale' is invalid (got 'de_DE', want a BCP 47 language tag, such as en-AU or de-DE)
      form field 'deviceScaleFactor' is invalid (got '11', want a number from 0 to 10)
      """

  Scenario: POST /forms/chromium/convert/html (Fail on Missing Fonts)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files                     | testdata/missing-font-html/index.html | file   |
      | failOnMissingFonts        | true                                  | field  |
      | Gotenberg-Output-Filename | foo                                   | header |
    Then the response status code should be 409
    Then the response body should match string:
      """
      The page uses fonts that are not installed: Another Missing Font, Missing Font. Install them on the server, load them with the page, or remove the 'failOnMissingFonts' form field to convert with replacement fonts.
      """
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files                     | testdata/missing-font-html/index.html | file   |
      | Gotenberg-Output-Filename | foo                                   | header |
    Then the response status code should be 200
    Then the response header "Gotenberg-Warnings" should be "missing-fonts: some fonts are not installed and others replace them; send failOnMissingFonts=true to get their names"
    Then the Gotenberg container should log the following entries:
      | Chromium drew these fonts with other fonts, as they are not installed: Another Missing Font, Missing Font |
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files                     | testdata/emulation-html/index.html | file   |
      | failOnMissingFonts        | true                               | field  |
      | Gotenberg-Output-Filename | foo                                | header |
    Then the response status code should be 200
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files                     | testdata/emulation-html/index.html | file   |
      | Gotenberg-Output-Filename | foo                                | header |
    Then the response status code should be 200
    Then the response header "Gotenberg-Warnings" should be ""

  Scenario: POST /forms/chromium/convert/html (Bad Request)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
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
      form file 'index.html' is required
      """
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files          | testdata/page-1-html/index.html | file  |
      | omitBackground | true                            | field |
    Then the response status code should be 400
    Then the response header "Content-Type" should be "text/plain; charset=UTF-8"
    Then the response body should match string:
      """
      omitBackground requires printBackground set to true
      """
    # Does not seems to happen on amd architectures anymore since Chromium 137.
    # See: https://github.com/gotenberg/gotenberg/actions/runs/15384321883/job/43280184372.
    #    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
    #      | files        | testdata/page-1-html/index.html | file  |
    #      | paperWidth   | 0                               | field |
    #      | paperHeight  | 0                               | field |
    #      | marginTop    | 1000000                         | field |
    #      | marginBottom | 1000000                         | field |
    #      | marginLeft   | 1000000                         | field |
    #      | marginRight  | 1000000                         | field |
    #    Then the response status code should be 400
    #    Then the response header "Content-Type" should be "text/plain; charset=UTF-8"
    #    Then the response body should match string:
    #      """
    #      Chromium refused the page setup; check the paper size and 'scale', and that the margins leave room on the page
    #      """
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files       | testdata/page-1-html/index.html | file  |
      | nativePages | foo                             | field |
    Then the response status code should be 400
    Then the response header "Content-Type" should be "text/plain; charset=UTF-8"
    Then the response body should match string:
      """
      Chromium cannot read the pages 'foo' of the form field 'nativePages'; valid values look like '1-4', '2' or '1,3,5-7'
      """
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files       | testdata/page-1-html/index.html | file  |
      | nativePages | 2-3                             | field |
    Then the response status code should be 400
    Then the response header "Content-Type" should be "text/plain; charset=UTF-8"
    Then the response body should match string:
      """
      The pages '2-3' of the form field 'nativePages' exceed the page count
      """
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files             | testdata/page-1-html/index.html | file  |
      | waitForExpression | undefined                       | field |
    Then the response status code should be 400
    Then the response header "Content-Type" should be "text/plain; charset=UTF-8"
    Then the response body should match string:
      """
      The expression 'undefined' (waitForExpression) returned an exception or undefined
      """
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files   | testdata/page-1-html/index.html | file  |
      | cookies | foo                             | field |
    Then the response status code should be 400
    Then the response header "Content-Type" should be "text/plain; charset=UTF-8"
    Then the response body should match string:
      """
      Invalid form data: form field 'cookies' is invalid (got 'foo', want a JSON array such as [{"name":"session","value":"abc","domain":"example.com"}]: invalid character 'o' in literal false (expecting 'a'))
      """
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files   | testdata/page-1-html/index.html           | file  |
      | cookies | [{"name":"yummy_cookie","value":"choco"}] | field |
    Then the response status code should be 400
    Then the response header "Content-Type" should be "text/plain; charset=UTF-8"
    Then the response body should match string:
      """
      Invalid form data: form field 'cookies' is invalid (got '[{"name":"yummy_cookie","value":"choco"}]', cookie 0 must have its name, value and domain set)
      """
    # Chromium refuses a cookie whose path does not start with a slash.
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files   | testdata/page-1-html/index.html                                                      | file  |
      | cookies | [{"name":"yummy_cookie","value":"choco","domain":"example.invalid","path":"nopath"}] | field |
    Then the response status code should be 400
    Then the response header "Content-Type" should be "text/plain; charset=UTF-8"
    Then the response body should match string:
      """
      Invalid form data: form field 'cookies' is invalid: Chromium refused cookie 0 ('yummy_cookie'); check the characters of its name and value, that its path starts with '/', and the rules of a __Secure- or __Host- name
      """
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files            | testdata/page-1-html/index.html | file  |
      | extraHttpHeaders | foo                             | field |
    Then the response status code should be 400
    Then the response header "Content-Type" should be "text/plain; charset=UTF-8"
    Then the response body should match string:
      """
      Invalid form data: form field 'extraHttpHeaders' is invalid (got 'foo', want a JSON object of strings such as {"X-Header":"value"}: invalid character 'o' in literal false (expecting 'a'))
      """
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files            | testdata/page-1-html/index.html | file  |
      | extraHttpHeaders | {"foo":"bar;scope;;"}           | field |
    Then the response status code should be 400
    Then the response header "Content-Type" should be "text/plain; charset=UTF-8"
    Then the response body should match string:
      """
      Invalid form data: form field 'extraHttpHeaders' is invalid (got '{"foo":"bar;scope;;"}', invalid scope 'scope' for header 'foo': provide a regex pattern after 'scope=')
      """
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files            | testdata/page-1-html/index.html | file  |
      | extraHttpHeaders | {"foo":"bar;scope=*."}          | field |
    Then the response status code should be 400
    Then the response header "Content-Type" should be "text/plain; charset=UTF-8"
    Then the response body should match string:
      """
      Invalid form data: form field 'extraHttpHeaders' is invalid (got '{"foo":"bar;scope=*."}', invalid scope regex pattern for header 'foo': error parsing regexp: missing argument to repetition operator in `*.`)
      """
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files                 | testdata/page-1-html/index.html | file  |
      | emulatedMediaFeatures | foo                             | field |
    Then the response status code should be 400
    Then the response header "Content-Type" should be "text/plain; charset=UTF-8"
    Then the response body should match string:
      """
      Invalid form data: form field 'emulatedMediaFeatures' is invalid (got 'foo', want a JSON object of media features, such as {"prefers-color-scheme":"dark"})
      """
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files  | testdata/page-1-html/index.html | file  |
      | stages | foo                             | field |
    Then the response status code should be 400
    Then the response header "Content-Type" should be "text/plain; charset=UTF-8"
    Then the response body should match string:
      """
      Invalid form data: form field 'stages' is invalid: stages must be a JSON array of objects: invalid character 'o' in literal false (expecting 'a')
      """
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files  | testdata/page-1-html/index.html | file  |
      | stages | [{"op":"shred"}]                | field |
    Then the response status code should be 400
    Then the response header "Content-Type" should be "text/plain; charset=UTF-8"
    Then the response body should match string:
      """
      Invalid form data: form field 'stages' is invalid: stage 0: unknown operation "shred"; the operations are attach, autotag, clear-metadata, compose, convert-colors, decrypt, delete, detach, encrypt, extract-attachments, extract-text, flatten-form, flatten-transparency, insert, merge, optimize, redact, remediate, render, rotate, select, set-bookmarks, set-form, set-metadata, sign, split, stamp-image, stamp-pdf, stamp-text, timestamp
      """
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files  | testdata/page-1-html/index.html | file  |
      | stages | [{"op":"split"}]                | field |
    Then the response status code should be 400
    Then the response header "Content-Type" should be "text/plain; charset=UTF-8"
    Then the response body should match string:
      """
      Invalid form data: form field 'stages' is invalid: stage 0: split: set "every" or "ranges"
      """
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files  | testdata/page-1-html/index.html      | file  |
      | stages | [{"op":"remediate","profile":"foo"}] | field |
    Then the response status code should be 400
    Then the response header "Content-Type" should be "text/plain; charset=UTF-8"
    Then the response body should contain string:
      """
      Invalid form data: form field 'stages' is invalid: stage 0: remediate: "profile" must be one of
      """
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files  | testdata/page-1-html/index.html                                      | file  |
      | stages | [{"op":"remediate","profile":"PDF/A-2b"},{"op":"rotate","angle":90}] | field |
    Then the response status code should be 400
    Then the response header "Content-Type" should be "text/plain; charset=UTF-8"
    Then the response body should match string:
      """
      Invalid form data: form field 'stages' is invalid: stage 1: "rotate" cannot follow "remediate": only encrypt, optimize, sign, timestamp, render, extract-attachments and extract-text may
      """
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files                     | testdata/page-1-html/index.html          | file   |
      | stages                    | [{"op":"rotate","angle":90,"pages":"5"}] | field  |
      | Gotenberg-Output-Filename | foo                                      | header |
    Then the response status code should be 400
    Then the response header "Content-Type" should be "text/plain; charset=UTF-8"
    Then the response body should contain string:
      """
      Stage 'rotate' failed on 'foo.pdf':
      """

  @pdf-split
  Scenario: POST /forms/chromium/convert/html (Split Intervals)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files  | testdata/pages-3-html/index.html | file  |
      | stages | [{"op":"split","every":2}]       | field |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "application/zip"
    Then there should be 2 PDF(s) in the response
    Then there should be the following file(s) in the response:
      | *_0.pdf |
      | *_1.pdf |
    Then the "*_0.pdf" PDF should have 2 page(s)
    Then the "*_1.pdf" PDF should have 1 page(s)
    Then the "*_0.pdf" PDF should have the following content at page 1:
      """
      Page 1
      """
    Then the "*_0.pdf" PDF should have the following content at page 2:
      """
      Page 2
      """
    Then the "*_1.pdf" PDF should have the following content at page 1:
      """
      Page 3
      """

  # See https://github.com/gotenberg/gotenberg/issues/1130.
  # A backslash is not a path separator on Linux, so filepath.Base leaves it in
  # place and it reaches the archive entry names. See GHSA-hwc4-gmrw-5222.
  @pdf-split
  @output-filename
  Scenario: POST /forms/chromium/convert/html (Split Windows Path As Output Filename)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files                     | testdata/pages-3-html/index.html   | file   |
      | stages                    | [{"op":"split","every":2}]         | field  |
      | Gotenberg-Output-Filename | ..\\..\\..\\Windows\\System32\\foo | header |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "application/zip"
    Then there should be 2 PDF(s) in the response
    Then there should be the following file(s) in the response:
      | foo.zip   |
      | foo_0.pdf |
      | foo_1.pdf |

  Scenario: POST /forms/chromium/convert/html (Split Rooted Windows Path As Output Filename)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files                     | testdata/pages-3-html/index.html | file   |
      | stages                    | [{"op":"split","every":2}]       | field  |
      | Gotenberg-Output-Filename | C:\\Windows\\Temp\\foo           | header |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "application/zip"
    Then there should be 2 PDF(s) in the response
    Then there should be the following file(s) in the response:
      | foo.zip   |
      | foo_0.pdf |
      | foo_1.pdf |

  Scenario: POST /forms/chromium/convert/html (Split Output Filename)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files                     | testdata/pages-3-html/index.html | file   |
      | stages                    | [{"op":"split","every":2}]       | field  |
      | Gotenberg-Output-Filename | foo                              | header |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "application/zip"
    Then there should be 2 PDF(s) in the response
    Then there should be the following file(s) in the response:
      | foo.zip   |
      | foo_0.pdf |
      | foo_1.pdf |
    Then the "foo_0.pdf" PDF should have 2 page(s)
    Then the "foo_1.pdf" PDF should have 1 page(s)
    Then the "foo_0.pdf" PDF should have the following content at page 1:
      """
      Page 1
      """
    Then the "foo_0.pdf" PDF should have the following content at page 2:
      """
      Page 2
      """
    Then the "foo_1.pdf" PDF should have the following content at page 1:
      """
      Page 3
      """

  @pdf-split
  Scenario: POST /forms/chromium/convert/html (Split Pages)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files  | testdata/pages-3-html/index.html    | file  |
      | stages | [{"op":"split","ranges":["2","3"]}] | field |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "application/zip"
    Then there should be 2 PDF(s) in the response
    Then there should be the following file(s) in the response:
      | *_0.pdf |
      | *_1.pdf |
    Then the "*_0.pdf" PDF should have 1 page(s)
    Then the "*_1.pdf" PDF should have 1 page(s)
    Then the "*_0.pdf" PDF should have the following content at page 1:
      """
      Page 2
      """
    Then the "*_1.pdf" PDF should have the following content at page 1:
      """
      Page 3
      """

  @pdf-split
  Scenario: POST /forms/chromium/convert/html (Split Pages & Unify)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files                     | testdata/pages-3-html/index.html | file   |
      | stages                    | [{"op":"select","pages":"2-3"}]  | field  |
      | Gotenberg-Output-Filename | foo                              | header |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "application/pdf"
    Then there should be 1 PDF(s) in the response
    Then there should be the following file(s) in the response:
      | foo.pdf |
    Then the "foo.pdf" PDF should have 2 page(s)
    Then the "foo.pdf" PDF should have the following content at page 1:
      """
      Page 2
      """
    Then the "foo.pdf" PDF should have the following content at page 2:
      """
      Page 3
      """

  @pdf-split
  Scenario: POST /forms/chromium/convert/html (Split Many PDFs - Lot of Pages)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files  | testdata/pages-12-html/index.html | file  |
      | stages | [{"op":"split","every":1}]        | field |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "application/zip"
    Then there should be 12 PDF(s) in the response
    Then there should be the following file(s) in the response:
      | *_0.pdf  |
      | *_1.pdf  |
      | *_2.pdf  |
      | *_3.pdf  |
      | *_4.pdf  |
      | *_5.pdf  |
      | *_6.pdf  |
      | *_7.pdf  |
      | *_8.pdf  |
      | *_9.pdf  |
      | *_10.pdf |
      | *_11.pdf |
    Then the "*_0.pdf" PDF should have 1 page(s)
    Then the "*_11.pdf" PDF should have 1 page(s)
    Then the "*_0.pdf" PDF should have the following content at page 1:
      """
      Page 1
      """
    Then the "*_11.pdf" PDF should have the following content at page 1:
      """
      Page 12
      """

  # The images show the printed document: Letter pages, at 36 dpi.
  @pdf-render
  Scenario: POST /forms/chromium/convert/html (Render)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files  | testdata/pages-3-html/index.html | file  |
      | stages | [{"op":"render","dpi":36}]       | field |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "application/zip"
    Then there should be 1 PDF(s) in the response
    Then there should be the following file(s) in the response:
      | *_1.png |
      | *_2.png |
      | *_3.png |

  @pdf-render
  Scenario: POST /forms/chromium/convert/html (Render, Drop PDF)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files                     | testdata/pages-3-html/index.html                      | file   |
      | stages                    | [{"op":"render","pages":"2","dpi":36,"dropPdf":true}] | field  |
      | Gotenberg-Output-Filename | foo                                                   | header |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "image/png"
    Then there should be the following file(s) in the response:
      | foo.png |

  # Markdown reads its headings, lists and tables from the structure tree:
  # Gotenberg prints a tagged PDF for it, nativeTaggedPdf left unset.
  @pdf-extract-text
  Scenario: POST /forms/chromium/convert/html (Markdown)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files                     | testdata/structure-html/index.html          | file   |
      | stages                    | [{"op":"extract-text","format":"markdown"}] | field  |
      | Gotenberg-Output-Filename | foo                                         | header |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "application/zip"
    Then there should be 1 PDF(s) in the response
    Then there should be the following file(s) in the response:
      | foo.pdf |
      | foo.md  |
    Then the "foo.pdf" PDF should be tagged
    Then the "foo.md" file should match string:
      """
      # Report

      A **bold** word and a [link](https://gotenberg.dev/docs).

      - One
      - Two

      | Name | Value |
      | --- | --- |
      | a | 1 |

      """

  @pdf-remediate
  Scenario: POST /forms/chromium/convert/html (PDF/A-1b)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files  | testdata/page-1-html/index.html           | file  |
      | stages | [{"op":"remediate","profile":"PDF/A-1b"}] | field |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "application/pdf"
    Then there should be 1 PDF(s) in the response
    Then the response PDF(s) should be valid "PDF/A-1b" with a tolerance of 0 failed rule(s)

  @pdf-remediate
  Scenario: POST /forms/chromium/convert/html (PDF/UA-1)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files           | testdata/page-1-html/index.html           | file  |
      | nativeTaggedPdf | true                                      | field |
      | stages          | [{"op":"remediate","profile":"PDF/UA-1"}] | field |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "application/pdf"
    Then there should be 1 PDF(s) in the response
    Then the response PDF(s) should be valid "PDF/UA-1" with a tolerance of 0 failed rule(s)

  # Chromium writes no structure tree here: the PDF/UA engine tags the pages.
  @pdf-remediate
  Scenario: POST /forms/chromium/convert/html (PDF/A-2b & PDF/UA-1)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files  | testdata/page-1-html/index.html                                                                               | file  |
      | stages | [{"op":"set-metadata","title":"Page 1"},{"op":"remediate","profile":["PDF/A-2b","PDF/UA-1"],"language":"en"}] | field |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "application/pdf"
    Then the response header "Gotenberg-Remediation-Residual" should be "0"
    Then the response PDF(s) should be valid "PDF/A-2b" with a tolerance of 0 failed rule(s)
    Then the response PDF(s) should be valid "PDF/UA-1" with a tolerance of 0 failed rule(s)

  @pdf-remediate
  @pdf-split
  Scenario: POST /forms/chromium/convert/html (Split & PDF/A-1b)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files  | testdata/pages-3-html/index.html                                   | file  |
      | stages | [{"op":"split","every":2},{"op":"remediate","profile":"PDF/A-1b"}] | field |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "application/zip"
    Then there should be 2 PDF(s) in the response
    Then there should be the following file(s) in the response:
      | *_0.pdf |
      | *_1.pdf |
    Then the "*_0.pdf" PDF should have 2 page(s)
    Then the "*_1.pdf" PDF should have 1 page(s)
    Then the "*_0.pdf" PDF should have the following content at page 1:
      """
      Page 1
      """
    Then the "*_0.pdf" PDF should have the following content at page 2:
      """
      Page 2
      """
    Then the "*_1.pdf" PDF should have the following content at page 1:
      """
      Page 3
      """
    Then the response PDF(s) should be valid "PDF/A-1b" with a tolerance of 0 failed rule(s)

  # See https://github.com/gotenberg/gotenberg/issues/1130.
  @pdf-remediate
  @pdf-split
  @output-filename
  Scenario: POST /forms/chromium/convert/html (Split & PDF/A-1b & Output Filename)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files                     | testdata/pages-3-html/index.html                                   | file   |
      | stages                    | [{"op":"split","every":2},{"op":"remediate","profile":"PDF/A-1b"}] | field  |
      | Gotenberg-Output-Filename | foo                                                                | header |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "application/zip"
    Then there should be 2 PDF(s) in the response
    Then there should be the following file(s) in the response:
      | foo.zip   |
      | foo_0.pdf |
      | foo_1.pdf |
    Then the "foo_0.pdf" PDF should have 2 page(s)
    Then the "foo_1.pdf" PDF should have 1 page(s)
    Then the "foo_0.pdf" PDF should have the following content at page 1:
      """
      Page 1
      """
    Then the "foo_0.pdf" PDF should have the following content at page 2:
      """
      Page 2
      """
    Then the "foo_1.pdf" PDF should have the following content at page 1:
      """
      Page 3
      """
    Then the response PDF(s) should be valid "PDF/A-1b" with a tolerance of 0 failed rule(s)

  @pdf-metadata
  Scenario: POST /forms/chromium/convert/html (Metadata)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files                     | testdata/page-1-html/index.html                                                                                                                               | file   |
      | stages                    | [{"op":"set-metadata","title":"Sample","author":"Julien Neuhart","subject":"Sample","creator":"Gotenberg","producer":"Gotenberg","keywords":"first, second"}] | field  |
      | Gotenberg-Output-Filename | foo                                                                                                                                                           | header |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "application/pdf"
    Then there should be 1 PDF(s) in the response
    Then there should be the following file(s) in the response:
      | foo.pdf |
    Then the "foo.pdf" PDF should have the "Title" metadata set to "Sample"
    Then the "foo.pdf" PDF should have the "Author" metadata set to "Julien Neuhart"
    Then the "foo.pdf" PDF should have the "Subject" metadata set to "Sample"
    Then the "foo.pdf" PDF should have the "Creator" metadata set to "Gotenberg"
    Then the "foo.pdf" PDF should have the "Producer" metadata set to "Gotenberg"

  @pdf-form
  Scenario: POST /forms/chromium/convert/html (Flatten)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files  | testdata/page-1-html/index.html | file  |
      | stages | [{"op":"flatten-form"}]         | field |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "application/pdf"
    Then there should be 1 PDF(s) in the response
    Then the response PDF(s) should be flatten

  # The optimize stage recompresses images losslessly and deduplicates streams.
  # litho does not re-encode to JPEG, so only success is asserted.
  # See https://github.com/gotenberg/gotenberg/issues/359.
  @pdf-optimize
  Scenario: POST /forms/chromium/convert/html (Optimize Images)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files                     | testdata/optimize-image-html/index.html | file   |
      | files                     | testdata/optimize-image-html/image.png  | file   |
      | Gotenberg-Output-Filename | foo                                     | header |
    Then the response status code should be 200
    Then the "foo.pdf" file size should be greater than 300 KB
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files                     | testdata/optimize-image-html/index.html | file   |
      | files                     | testdata/optimize-image-html/image.png  | file   |
      | stages                    | [{"op":"optimize"}]                     | field  |
      | Gotenberg-Output-Filename | foo                                     | header |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "application/pdf"

  @pdf-encrypt
  Scenario: POST /forms/chromium/convert/html (Encrypt - user password only)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files  | testdata/page-1-html/index.html         | file  |
      | stages | [{"op":"encrypt","userPassword":"foo"}] | field |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "application/pdf"
    Then there should be 1 PDF(s) in the response
    Then the response PDF(s) should be encrypted

  @pdf-encrypt
  Scenario: POST /forms/chromium/convert/html (Encrypt - both user and owner passwords)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files  | testdata/page-1-html/index.html                               | file  |
      | stages | [{"op":"encrypt","userPassword":"foo","ownerPassword":"bar"}] | field |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "application/pdf"
    Then there should be 1 PDF(s) in the response
    Then the response PDF(s) should be encrypted

  @pdf-stamp
  Scenario: POST /forms/chromium/convert/html (Watermark - Text)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files  | testdata/page-1-html/index.html                           | file  |
      | stages | [{"op":"stamp-text","text":"CONFIDENTIAL","opacity":0.3}] | field |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "application/pdf"
    Then there should be 1 PDF(s) in the response

  @pdf-stamp
  Scenario: POST /forms/chromium/convert/html (Stamp - Text)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files  | testdata/page-1-html/index.html      | file  |
      | stages | [{"op":"stamp-text","text":"DRAFT"}] | field |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "application/pdf"
    Then there should be 1 PDF(s) in the response

  @pdf-rotate
  Scenario: POST /forms/chromium/convert/html (Rotate 90)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files                     | testdata/page-1-html/index.html | file   |
      | stages                    | [{"op":"rotate","angle":90}]    | field  |
      | Gotenberg-Output-Filename | foo                             | header |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "application/pdf"
    Then there should be 1 PDF(s) in the response
    Then the "foo.pdf" PDF page 1 should be rotated by 90 degrees

  @pdf-attach
  Scenario: POST /forms/chromium/convert/html (Attach)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files                     | testdata/page-1-html/index.html                                             | file   |
      | files                     | testdata/embed_1.xml                                                        | file   |
      | files                     | testdata/embed_2.xml                                                        | file   |
      | stages                    | [{"op":"attach","file":"embed_1.xml"},{"op":"attach","file":"embed_2.xml"}] | field  |
      | Gotenberg-Output-Filename | foo                                                                         | header |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "application/pdf"
    Then there should be 1 PDF(s) in the response
    Then there should be the following file(s) in the response:
      | foo.pdf |
    Then the response PDF(s) should have the "embed_1.xml" file embedded
    Then the response PDF(s) should have the "embed_2.xml" file embedded

  # Attaching files to a PDF/A-3 document needs a relationship, here Data.
  @pdf-remediate
  @pdf-metadata
  @pdf-stamp
  @pdf-form
  @pdf-attach
  Scenario: POST /forms/chromium/convert/html (PDF/A-3b & Metadata & Flatten & Attach)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files                     | testdata/page-1-html/index.html                                                                                                                                                                                                                                                                                                                   | file   |
      | files                     | testdata/embed_1.xml                                                                                                                                                                                                                                                                                                                              | file   |
      | files                     | testdata/embed_2.xml                                                                                                                                                                                                                                                                                                                              | file   |
      | stages                    | [{"op":"set-metadata","title":"Sample","author":"Julien Neuhart","subject":"Sample","creator":"Gotenberg","producer":"Gotenberg","keywords":"first, second"},{"op":"flatten-form"},{"op":"attach","file":"embed_1.xml","relationship":"Data"},{"op":"attach","file":"embed_2.xml","relationship":"Data"},{"op":"remediate","profile":"PDF/A-3b"}] | field  |
      | Gotenberg-Output-Filename | foo                                                                                                                                                                                                                                                                                                                                               | header |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "application/pdf"
    Then there should be 1 PDF(s) in the response
    Then there should be the following file(s) in the response:
      | foo.pdf |
    Then the response PDF(s) should be valid "PDF/A-3b" with a tolerance of 0 failed rule(s)
    Then the response PDF(s) should be flatten
    Then the response PDF(s) should have the "embed_1.xml" file embedded
    Then the response PDF(s) should have the "embed_2.xml" file embedded
    Then the "foo.pdf" PDF should have the "Title" metadata set to "Sample"
    Then the "foo.pdf" PDF should have the "Author" metadata set to "Julien Neuhart"
    Then the "foo.pdf" PDF should have the "Subject" metadata set to "Sample"
    Then the "foo.pdf" PDF should have the "Creator" metadata set to "Gotenberg"
    Then the "foo.pdf" PDF should have the "Producer" metadata set to "Gotenberg"

  Scenario: POST /forms/chromium/convert/html (Routes Disabled)
    Given I have a Gotenberg container with the following environment variable(s):
      | CHROMIUM_DISABLE_ROUTES | true |
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files | testdata/page-1-html/index.html | file |
    Then the response status code should be 404

  Scenario: POST /forms/chromium/convert/html (Gotenberg Trace)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files           | testdata/page-1-html/index.html | file   |
      | Gotenberg-Trace | forms_chromium_convert_html     | header |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "application/pdf"
    Then the response header "Gotenberg-Trace" should be "forms_chromium_convert_html"
    Then the Gotenberg container should log the following entries:
      | "correlation_id":"forms_chromium_convert_html" |

  @download-from
  Scenario: POST /forms/chromium/convert/html (Download From)
    Given I have a default Gotenberg container
    Given I have a static server
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | downloadFrom | [{"url":"{helper}/static/testdata/page-1-html/index.html","extraHttpHeaders":{"X-Foo":"bar"}}] | field |
    Then the response status code should be 200
    Then the file request header "X-Foo" should be "bar"
    Then the response header "Content-Type" should be "application/pdf"

  @webhook
  Scenario: POST /forms/chromium/convert/html (Webhook)
    Given I have a default Gotenberg container
    Given I have a webhook server
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files                        | testdata/page-1-html/index.html | file   |
      | Gotenberg-Output-Filename    | foo                             | header |
      | Gotenberg-Webhook-Url        | {helper}/webhook                | header |
      | Gotenberg-Webhook-Events-Url | {helper}/webhook/events         | header |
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

  Scenario: POST /forms/chromium/convert/html (Basic Auth)
    Given I have a Gotenberg container with the following environment variable(s):
      | API_ENABLE_BASIC_AUTH             | true |
      | GOTENBERG_API_BASIC_AUTH_USERNAME | foo  |
      | GOTENBERG_API_BASIC_AUTH_PASSWORD | bar  |
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files | testdata/page-1-html/index.html | file |
    Then the response status code should be 401

  Scenario: POST /foo/forms/chromium/convert/html (Root Path)
    Given I have a Gotenberg container with the following environment variable(s):
      | API_ENABLE_DEBUG_ROUTE | true  |
      | API_ROOT_PATH          | /foo/ |
    When I make a "POST" request to Gotenberg at the "/foo/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files | testdata/page-1-html/index.html | file |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "application/pdf"

  # See: https://github.com/gotenberg/gotenberg/issues/1505.
  Scenario: POST /forms/chromium/convert/html (Asset)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files                     | testdata/html-with-asset/index.html | file   |
      | files                     | testdata/html-with-asset/image.png  | file   |
      | Gotenberg-Output-Filename | foo                                 | header |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "application/pdf"
    Then there should be 1 PDF(s) in the response
    Then the "foo.pdf" PDF should have 1 page(s)
    Then the "foo.pdf" PDF should have 1 image(s)

  Scenario: POST /forms/chromium/convert/html (Stage On Empty Selection)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files                     | testdata/page-1-html/index.html                                                       | file   |
      | files                     | testdata/watermark.png                                                                | file   |
      | stages                    | [{"op":"stamp-image","image":"watermark.png","pages":"!1","onEmptySelection":"skip"}] | field  |
      | Gotenberg-Output-Filename | foo                                                                                   | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF should have 1 page(s)
    Then the "foo.pdf" PDF should have 0 image(s)
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files  | testdata/page-1-html/index.html                             | file  |
      | files  | testdata/watermark.png                                      | file  |
      | stages | [{"op":"stamp-image","image":"watermark.png","pages":"!1"}] | field |
    Then the response status code should be 400
    Then the response body should contain string:
      """
      "!1" selects no pages in a 1-page document
      """

  Scenario: POST /forms/chromium/convert/html (Stage file not uploaded => 400)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files  | testdata/page-1-html/index.html               | file  |
      | stages | [{"op":"stamp-pdf","source":"/etc/hostname"}] | field |
    Then the response status code should be 400
    Then the response body should match string:
      """
      Invalid form data: form file '/etc/hostname' is required; the request has 'index.html'
      """

  # See: https://github.com/gotenberg/gotenberg/issues/1722.
  Scenario: POST /forms/chromium/convert/html (Stages Disabled)
    Given I have a Gotenberg container with the following environment variable(s):
      | PDF_DISABLE_STAGES | true |
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files  | testdata/page-1-html/index.html | file  |
      | stages | [{"op":"render"}]               | field |
    Then the response status code should be 400
    Then the response body should match string:
      """
      Invalid form data: form field 'stages' is disabled on this instance; send the request without it
      """
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files | testdata/page-1-html/index.html | file |
    Then the response status code should be 200
    Then there should be 1 PDF(s) in the response
    # --pdf-disable-routes governs the PDF routes, stages included.
    When I make a "POST" request to Gotenberg at the "/forms/pdf/pipe" endpoint with the following form data and header(s):
      | files  | testdata/page_1.pdf          | file  |
      | stages | [{"op":"rotate","angle":90}] | field |
    Then the response status code should be 200

  # See: https://github.com/gotenberg/gotenberg/issues/1500.
  Scenario: POST /forms/chromium/convert/html (Long Filename)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files                     | testdata/page-1-html/index.html | file   |
      | Gotenberg-Output-Filename | foo                             | header |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "application/pdf"
    Then there should be 1 PDF(s) in the response
    Then the "foo.pdf" PDF should have 1 page(s)

  # Over --chromium-max-memory, Gotenberg restarts Chromium, which fails every
  # conversion in flight with a 503: it cannot tell which page held the memory.
  # 1MB sits under Chromium's own memory, so any conversion exceeds it.
  Scenario: POST /forms/chromium/convert/html (Memory Limit)
    Given I have a Gotenberg container with the following environment variable(s):
      | CHROMIUM_MAX_MEMORY | 1MB |
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files | testdata/page-1-html/index.html | file |
    Then the response status code should be 503
    Then the response body should contain string:
      """
      Chromium exceeded its memory limit while processing the request (it held
      """
    Then the response body should contain string:
      """
      MB, over the 1MB allowed), and Gotenberg restarted it. Retry; if the request alone exceeds it, reduce the page, or raise --chromium-max-memory (env CHROMIUM_MAX_MEMORY) on the server.
      """
    When I make a "POST" request to Gotenberg at the "/forms/chromium/convert/html" endpoint with the following form data and header(s):
      | files | testdata/page-1-html/index.html | file |
    Then the response status code should be 503

  # An instance the deprecated Chromium flags protect stays protected on the
  # routes that load what a page names without Chromium.
  @chromium-ssrf
  Scenario: POST /forms/convert/html (Outbound Rules, Deprecated Chromium Flags)
    Given I have a Gotenberg container with the following environment variable(s):
      | CHROMIUM_ALLOW_LIST       |      |
      | LIBREOFFICE_ALLOW_LIST    |      |
      | CHROMIUM_DENY_PRIVATE_IPS | true |
    Given I have a static server
    When I make a "POST" request to Gotenberg at the "/forms/convert/html" endpoint with the following form data and header(s):
      | downloadFrom                | [{"url":"{helper}/canary-page/testdata/canary-stylesheet-html/index.html"}] | field |
      | failOnResourceLoadingFailed | true                                                                        | field |
    Then the response status code should be 409
    Then the helper server should NOT have received a canary request
    Then the Gotenberg container should log the following entries:
      | outbound request blocked |
