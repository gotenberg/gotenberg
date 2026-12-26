@convert
@convert-html
Feature: /forms/convert/html

  Scenario: POST /forms/convert/html (Default)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/convert/html" endpoint with the following form data and header(s):
      | files                     | testdata/pages-3-html/index.html | file   |
      | Gotenberg-Output-Filename | foo                              | header |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "application/pdf"
    Then the "foo.pdf" PDF should have 3 page(s)
    Then the "foo.pdf" PDF first page should be 612x792 points
    Then the "foo.pdf" PDF should be tagged
    Then the "foo.pdf" PDF should have a document outline
    Then the "foo.pdf" PDF should have the following content at page 3:
      """
      Page 3
      """

  Scenario: POST /forms/convert/html (Asset)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/convert/html" endpoint with the following form data and header(s):
      | files                       | testdata/html-with-asset/index.html | file   |
      | files                       | testdata/html-with-asset/image.png  | file   |
      | failOnResourceLoadingFailed | true                                | field  |
      | Gotenberg-Output-Filename   | foo                                 | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF should have 1 image(s)
    When I make a "POST" request to Gotenberg at the "/forms/convert/html" endpoint with the following form data and header(s):
      | files | testdata/html-with-asset/index.html | file |
    Then the response status code should be 200
    Then the response header "Gotenberg-Warnings" should be "resource-failed: some resources do not load; send failOnResourceLoadingFailed=true to get the first one"
    When I make a "POST" request to Gotenberg at the "/forms/convert/html" endpoint with the following form data and header(s):
      | files                       | testdata/html-with-asset/index.html | file  |
      | failOnResourceLoadingFailed | true                                | field |
    Then the response status code should be 409
    Then the response body should contain string:
      """
      image.png
      """

  # The picture has 307,200 pixels.
  Scenario: POST /forms/convert/html (Limit Reached)
    Given I have a Gotenberg container with the following environment variable(s):
      | PDF_MAX_IMAGE_PIXELS | 100000 |
    When I make a "POST" request to Gotenberg at the "/forms/convert/html" endpoint with the following form data and header(s):
      | files | testdata/optimize-image-html/index.html | file |
      | files | testdata/optimize-image-html/image.png  | file |
    Then the response status code should be 200
    Then the response header "Gotenberg-Warnings" should contain "limit-reached"
    When I make a "POST" request to Gotenberg at the "/forms/convert/html" endpoint with the following form data and header(s):
      | files              | testdata/optimize-image-html/index.html | file  |
      | files              | testdata/optimize-image-html/image.png  | file  |
      | failOnLimitReached | true                                    | field |
    Then the response status code should be 422
    Then the response body should contain string:
      """
      --pdf-max-image-pixels (env PDF_MAX_IMAGE_PIXELS), now 100000 pixels
      """

  Scenario: POST /forms/convert/html (Paper, Margins & Scale)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/convert/html" endpoint with the following form data and header(s):
      | files                     | testdata/page-1-html/index.html | file   |
      | paperSize                 | Letter                          | field  |
      | landscape                 | true                            | field  |
      | marginTop                 | 1in                             | field  |
      | scale                     | 0.5                             | field  |
      | Gotenberg-Output-Filename | foo                             | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF first page should be 792x612 points

  Scenario: POST /forms/convert/html (Single Page)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/convert/html" endpoint with the following form data and header(s):
      | files                     | testdata/pages-12-html/index.html | file   |
      | singlePage                | true                              | field  |
      | Gotenberg-Output-Filename | foo                               | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF should have 1 page(s)
    Then the "foo.pdf" PDF should have the following content at page 1:
      """
      Page 12
      """

  Scenario: POST /forms/convert/html (Header & Footer)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/convert/html" endpoint with the following form data and header(s):
      | files                     | testdata/pages-12-html/index.html       | file   |
      | files                     | testdata/header-footer-html/header.html | file   |
      | files                     | testdata/header-footer-html/footer.html | file   |
      | Gotenberg-Output-Filename | foo                                     | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF should have 12 page(s)
    Then the "foo.pdf" PDF should have content matching "Pages 12" at page 1, artifacts included
    Then the "foo.pdf" PDF should have content matching "12 of 12" at page 12, artifacts included

  # The page is as wide as its @page size, 100 by 50 mm, and grows to hold the
  # content that does not fit it.
  Scenario: POST /forms/convert/html (Single Page & CSS Page Size)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/convert/html" endpoint with the following form data and header(s):
      | files                     | testdata/css-page-size-html/index.html | file   |
      | singlePage                | true                                   | field  |
      | preferCssPageSize         | true                                   | field  |
      | Gotenberg-Output-Filename | foo                                    | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF should have 1 page(s)
    Then the "foo.pdf" PDF first page should be 283x241 points
    Then the "foo.pdf" PDF should have the following content at page 1:
      """
      Last line
      """

  Scenario: POST /forms/convert/html (Header & Footer Pages)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/convert/html" endpoint with the following form data and header(s):
      | files                     | testdata/pages-12-html/index.html       | file   |
      | files                     | testdata/header-footer-html/header.html | file   |
      | files                     | testdata/header-footer-html/footer.html | file   |
      | headerPages               | odd,!1                                  | field  |
      | footerPages               | !last                                   | field  |
      | Gotenberg-Output-Filename | foo                                     | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF should NOT have content matching "Pages 12" at page 1, artifacts included
    Then the "foo.pdf" PDF should NOT have content matching "Pages 12" at page 2, artifacts included
    Then the "foo.pdf" PDF should have content matching "Pages 12" at page 3, artifacts included
    Then the "foo.pdf" PDF should have content matching "11 of 12" at page 11, artifacts included
    Then the "foo.pdf" PDF should NOT have content matching "12 of 12" at page 12, artifacts included

  # The header takes 165 points, its 15 points from the page edge included: the
  # margin grows to it, and the single page by as much. On a page of 144 points,
  # it leaves no room.
  Scenario: POST /forms/convert/html (Tall Header)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/convert/html" endpoint with the following form data and header(s):
      | files                     | testdata/css-page-size-html/index.html | file   |
      | files                     | testdata/tall-header-html/header.html  | file   |
      | singlePage                | true                                   | field  |
      | preferCssPageSize         | true                                   | field  |
      | Gotenberg-Output-Filename | foo                                    | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF should have 1 page(s)
    Then the "foo.pdf" PDF first page should be 283x392 points
    Then the "foo.pdf" PDF should have content matching "Tall header 1" at page 1, artifacts included
    When I make a "POST" request to Gotenberg at the "/forms/convert/html" endpoint with the following form data and header(s):
      | files       | testdata/page-1-html/index.html       | file  |
      | files       | testdata/tall-header-html/header.html | file  |
      | paperWidth  | 4                                     | field |
      | paperHeight | 2                                     | field |
    Then the response status code should be 400
    Then the response body should contain string:
      """
      the header and the footer leave no room for the document: the page is 144 points tall, its top margin 165 points
      """

  # The page count is unknown to the client: a page past the last one shows
  # nothing.
  Scenario: POST /forms/convert/html (Header Pages Past The Last One)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/convert/html" endpoint with the following form data and header(s):
      | files                     | testdata/page-1-html/index.html         | file   |
      | files                     | testdata/header-footer-html/footer.html | file   |
      | footerPages               | 2-                                      | field  |
      | Gotenberg-Output-Filename | foo                                     | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF should NOT have content matching "1 of 1" at page 1, artifacts included

  # The total is the number of the last page. The pages of a field count from 1.
  Scenario: POST /forms/convert/html (First Page Number)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/convert/html" endpoint with the following form data and header(s):
      | files                     | testdata/pages-3-html/index.html        | file   |
      | files                     | testdata/header-footer-html/footer.html | file   |
      | firstPageNumber           | 11                                      | field  |
      | footerPages               | 1,3                                     | field  |
      | Gotenberg-Output-Filename | foo                                     | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF should have content matching "11 of 13" at page 1, artifacts included
    Then the "foo.pdf" PDF should NOT have content matching "12 of 13" at page 2, artifacts included
    Then the "foo.pdf" PDF should have content matching "13 of 13" at page 3, artifacts included
    When I make a "POST" request to Gotenberg at the "/forms/convert/html" endpoint with the following form data and header(s):
      | files                     | testdata/pages-3-html/index.html        | file   |
      | files                     | testdata/header-footer-html/footer.html | file   |
      | firstPageNumber           | 0                                       | field  |
      | pages                     | 2-3                                     | field  |
      | footerPages               | !2                                      | field  |
      | Gotenberg-Output-Filename | foo                                     | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF should have 2 page(s)
    Then the "foo.pdf" PDF should NOT have content matching "1 of 2" at page 1, artifacts included
    Then the "foo.pdf" PDF should have content matching "2 of 2" at page 2, artifacts included

  Scenario: POST /forms/convert/html (All Pages)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/convert/html" endpoint with the following form data and header(s):
      | files                     | testdata/pages-3-html/index.html        | file   |
      | files                     | testdata/header-footer-html/footer.html | file   |
      | pages                     | all                                     | field  |
      | footerPages               | all                                     | field  |
      | Gotenberg-Output-Filename | foo                                     | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF should have 3 page(s)
    Then the "foo.pdf" PDF should have content matching "1 of 3" at page 1, artifacts included
    Then the "foo.pdf" PDF should have content matching "3 of 3" at page 3, artifacts included

  @convert-ssrf
  Scenario: POST /forms/convert/html (Outbound Rules)
    Given I have a default Gotenberg container
    Given I have a static server
    When I make a "POST" request to Gotenberg at the "/forms/convert/html" endpoint with the following form data and header(s):
      | downloadFrom | [{"url":"{helper}/canary-page/testdata/canary-stylesheet-html/index.html"}] | field |
    Then the response status code should be 200
    Then the helper server should have received a canary request

  # The outbound rules refuse the style sheet the page links. The client never
  # learns that a rule did.
  @convert-ssrf
  Scenario: POST /forms/convert/html (Outbound Rules, Refused)
    Given I have a Gotenberg container with the following environment variable(s):
      | API_DOWNLOAD_FROM_ALLOW_LIST           |                      |
      | OUTBOUND_DENY                          | private              |
      | API_DOWNLOAD_FROM_OUTBOUND_DENY_EXCEPT | host.docker.internal |
    Given I have a static server
    When I make a "POST" request to Gotenberg at the "/forms/convert/html" endpoint with the following form data and header(s):
      | downloadFrom                | [{"url":"{helper}/canary-page/testdata/canary-stylesheet-html/index.html"}] | field |
      | failOnResourceLoadingFailed | true                                                                        | field |
    Then the response status code should be 409
    Then the response body should contain string:
      """
      style.css
      """
    Then the helper server should NOT have received a canary request
    Then the Gotenberg container should log the following entries:
      | outbound request blocked |

  # Ignoring the field would drop the encryption and still answer 200.
  Scenario: POST /forms/convert/html (Stages Sent As A File)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/convert/html" endpoint with the following form data and header(s):
      | files  | testdata/page-1-html/index.html | file |
      | stages | testdata/page-1-html/index.html | file |
    Then the response status code should be 400
    Then the response body should match string:
      """
      Invalid form data: form field 'stages' arrived as a file; send it as text, without a filename
      """

  Scenario: POST /forms/convert/html (Bad Request)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/convert/html" endpoint with the following form data and header(s):
      | files | testdata/page_1.docx | file |
    Then the response status code should be 400
    Then the response body should contain string:
      """
      form file 'index.html' is required; the request has 'page_1.docx'
      """
    When I make a "POST" request to Gotenberg at the "/forms/convert/html" endpoint with the following form data and header(s):
      | files     | testdata/page-1-html/index.html | file  |
      | waitDelay | 1s                              | field |
    Then the response status code should be 400
    Then the response body should match string:
      """
      Invalid form data: form field 'waitDelay' is unknown to this route; this route runs no JavaScript, so there is nothing to wait for: use /forms/chromium/convert/html, on an image with Chromium, for a page that needs it
      """
    When I make a "POST" request to Gotenberg at the "/forms/convert/html" endpoint with the following form data and header(s):
      | files      | testdata/page-1-html/index.html | file  |
      | singlePage | true                            | field |
      | pages      | 1                               | field |
    Then the response status code should be 400
    Then the response body should match string:
      """
      Invalid form data: set 'singlePage' or 'pages', not both
      """
    When I make a "POST" request to Gotenberg at the "/forms/convert/html" endpoint with the following form data and header(s):
      | files           | testdata/page-1-html/index.html         | file  |
      | files           | testdata/header-footer-html/header.html | file  |
      | headerPages     | 3-1                                     | field |
      | firstPageNumber | -1                                      | field |
    Then the response status code should be 400
    Then the response body should match string:
      """
      Invalid form data: form field 'headerPages' is invalid (got '3-1', want pages, such as "1", "2-", "1-3,5", "odd", "last" or "!1")
      form field 'firstPageNumber' is invalid (got '-1', want 0 or more)
      """
    When I make a "POST" request to Gotenberg at the "/forms/convert/html" endpoint with the following form data and header(s):
      | files       | testdata/page-1-html/index.html | file  |
      | footerPages | odd                             | field |
    Then the response status code should be 400
    Then the response body should match string:
      """
      Invalid form data: form field 'footerPages' has no effect without a 'footer.html' file: send the file, or remove the field
      """
