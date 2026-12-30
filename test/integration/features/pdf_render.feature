@pdf
@pdf-render
Feature: /forms/pdf/render

  Scenario: POST /forms/pdf/render (Every Page)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/pdf/render" endpoint with the following form data and header(s):
      | files | testdata/pages_3.pdf | file  |
      | dpi   | 36                   | field |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "application/zip"
    Then there should be 0 PDF(s) in the response
    Then there should be the following file(s) in the response:
      | pages_3_1.png |
      | pages_3_2.png |
      | pages_3_3.png |
    Then the "pages_3_1.png" image should be 224x316 pixels
    Then the "pages_3_1.png" image pixel at 0,0 should be "#ffffff"

  Scenario: POST /forms/pdf/render (One Page)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/pdf/render" endpoint with the following form data and header(s):
      | files                     | testdata/pages_3.pdf | file   |
      | pages                     | 2                    | field  |
      | format                    | jpeg                 | field  |
      | quality                   | 80                   | field  |
      | Gotenberg-Output-Filename | foo                  | header |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "image/jpeg"
    Then there should be the following file(s) in the response:
      | foo.jpeg |
    Then the "foo.jpeg" image should be 930x1316 pixels

  Scenario: POST /forms/pdf/pipe (Render)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/pdf/pipe" endpoint with the following form data and header(s):
      | files  | testdata/page_1.pdf                                                                | file  |
      | files  | testdata/pages_3.pdf                                                               | file  |
      | stages | [{"op":"merge"},{"op":"encrypt","userPassword":"u"},{"op":"render","pages":"1,4"}] | field |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "application/zip"
    Then there should be 1 PDF(s) in the response
    Then there should be the following file(s) in the response:
      | page_1.pdf   |
      | page_1_1.png |
      | page_1_4.png |

  Scenario: POST /forms/pdf/pipe (Render, Drop PDF)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/pdf/pipe" endpoint with the following form data and header(s):
      | files  | testdata/page_1.pdf                                                    | file  |
      | files  | testdata/pages_3.pdf                                                   | file  |
      | stages | [{"op":"merge"},{"op":"render","pages":"1,4","dpi":36,"dropPdf":true}] | field |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "application/zip"
    Then there should be 0 PDF(s) in the response
    Then there should be the following file(s) in the response:
      | page_1_1.png |
      | page_1_4.png |

  # litho ships no font: a font the document does not embed, such as the
  # Helvetica of a stamped text, draws with the system's. The placeholder box
  # drawn without one would leave the inside of the H's left stem white.
  Scenario: POST /forms/pdf/pipe (Render Non-Embedded Fonts)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/pdf/pipe" endpoint with the following form data and header(s):
      | files  | testdata/page_1.pdf                                                                      | file  |
      | stages | [{"op":"stamp-text","text":"H","x":100,"y":300,"fontSize":200},{"op":"render","dpi":72}] | field |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "application/zip"
    Then there should be the following file(s) in the response:
      | page_1.pdf   |
      | page_1_1.png |
    Then the "page_1_1.png" image pixel at 125,300 should be "#000000"

  Scenario: POST /forms/pdf/pipe (Too Many Images)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/pdf/pipe" endpoint with the following form data and header(s):
      | files  | testdata/pages_3.pdf                                                                      | file  |
      | stages | [{"op":"compose","paperSize":"A4","placements":[{"page":1001}]},{"op":"render","dpi":10}] | field |
    Then the response status code should be 400
    Then the response body should match string:
      """
      Stage 'render' brings the request to 1001 images, past the maximum of 1000: one per page of its PDFs, or 1000 when they have fewer pages. Select fewer "pages", or send several requests
      """

  Scenario: POST /forms/pdf/render (Every Page Of A Long PDF)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/pdf/render" endpoint with the following form data and header(s):
      | files | testdata/pages_1100.pdf | file  |
      | dpi   | 10                      | field |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "application/zip"

  Scenario: POST /forms/pdf/render (Bad Request)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/pdf/render" endpoint with the following form data and header(s):
      | files  | testdata/page_1.pdf | file  |
      | format | webp                | field |
    Then the response status code should be 400
    Then the response body should match string:
      """
      Invalid form data: render: "format" must be png or jpeg, got "webp"
      """
    When I make a "POST" request to Gotenberg at the "/forms/pdf/render" endpoint with the following form data and header(s):
      | files | testdata/page_1.pdf | file  |
      | pages | 2                   | field |
    Then the response status code should be 400
    Then the response body should contain string:
      """
      Stage 'render' failed on 'page_1.pdf'
      """
    When I make a "POST" request to Gotenberg at the "/forms/pdf/pipe" endpoint with the following form data and header(s):
      | files  | testdata/page_1.pdf                          | file  |
      | stages | [{"op":"render"},{"op":"rotate","angle":90}] | field |
    Then the response status code should be 400
    Then the response body should match string:
      """
      Invalid form data: form field 'stages' is invalid: stage 0: "render" must be the last stage
      """

  Scenario: POST /forms/pdf/render (Max Render Pixels)
    Given I have a Gotenberg container with the following environment variable(s):
      | PDF_MAX_RENDER_PIXELS | 500000 |
    When I make a "POST" request to Gotenberg at the "/forms/pdf/render" endpoint with the following form data and header(s):
      | files | testdata/page_1.pdf | file |
    Then the response status code should be 400
    Then the response body should contain string:
      """
      Stage 'render' failed on 'page_1.pdf': page 1: page render exceeds its budget
      """
    Then the response body should contain string:
      """
      exceeds 500000 pixels; draw at a lower 'dpi', or raise --pdf-max-render-pixels (env PDF_MAX_RENDER_PIXELS), now 500000 pixels
      """
    When I make a "POST" request to Gotenberg at the "/forms/pdf/render" endpoint with the following form data and header(s):
      | files | testdata/page_1.pdf | file  |
      | dpi   | 72                  | field |
    Then the response status code should be 200
    Then the "page_1_1.png" image should be 447x632 pixels

  @webhook
  Scenario: POST /forms/pdf/render (Webhook)
    Given I have a default Gotenberg container
    Given I have a webhook server
    When I make a "POST" request to Gotenberg at the "/forms/pdf/render" endpoint with the following form data and header(s):
      | files                        | testdata/pages_3.pdf    | file   |
      | dpi                          | 36                      | field  |
      | Gotenberg-Webhook-Url        | {helper}/webhook        | header |
      | Gotenberg-Webhook-Events-Url | {helper}/webhook/events | header |
    Then the response status code should be 204
    When I wait for the asynchronous request to the webhook
    Then the webhook request header "Content-Type" should be "application/zip"

  Scenario: POST /forms/pdf/render (Invalid Numbers)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/pdf/render" endpoint with the following form data and header(s):
      | files   | testdata/page_1.pdf | file  |
      | format  | jpeg                | field |
      | quality | 0                   | field |
    Then the response status code should be 400
    Then the response body should match string:
      """
      Invalid form data: render: "quality" must be between 1 and 100, got 0
      """
    When I make a "POST" request to Gotenberg at the "/forms/pdf/render" endpoint with the following form data and header(s):
      | files   | testdata/page_1.pdf | file  |
      | format  | jpeg                | field |
      | quality | 101                 | field |
    Then the response status code should be 400
    Then the response body should match string:
      """
      Invalid form data: render: "quality" must be between 1 and 100, got 101
      """
    When I make a "POST" request to Gotenberg at the "/forms/pdf/render" endpoint with the following form data and header(s):
      | files | testdata/page_1.pdf | file  |
      | dpi   | 0                   | field |
    Then the response status code should be 400
    Then the response body should match string:
      """
      Invalid form data: render: "dpi" must be at least 1, got 0
      """
    When I make a "POST" request to Gotenberg at the "/forms/pdf/render" endpoint with the following form data and header(s):
      | files | testdata/page_1.pdf | file  |
      | dpi   | -72                 | field |
    Then the response status code should be 400
    Then the response body should match string:
      """
      Invalid form data: render: "dpi" must be at least 1, got -72
      """

  Scenario: POST /forms/pdf/render (Picture Over The Limit)
    Given I have a Gotenberg container with the following environment variable(s):
      | PDF_MAX_IMAGE_PIXELS | 1000 |
    When I make a "POST" request to Gotenberg at the "/forms/pdf/render" endpoint with the following form data and header(s):
      | files | testdata/progressive_jpeg.pdf | file |
    Then the response status code should be 400
    Then the response body should match string:
      """
      Stage 'render' failed on 'progressive_jpeg.pdf': page 1: page render exceeds its budget: image exceeds the pixel budget: 400x300 is more than 1000 pixels; send a smaller image, or raise --pdf-max-image-pixels (env PDF_MAX_IMAGE_PIXELS), now 1000 pixels
      """
