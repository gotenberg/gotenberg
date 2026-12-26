@debug
Feature: /debug

  Scenario: GET /debug (Disabled)
    Given I have a default Gotenberg container
    When I make a "GET" request to Gotenberg at the "/debug" endpoint
    Then the response status code should be 404

  Scenario: GET /debug (Enabled)
    Given I have a Gotenberg container with the following environment variable(s):
      | API_ENABLE_DEBUG_ROUTE | true |
    When I make a "GET" request to Gotenberg at the "/debug" endpoint
    Then the response status code should be 200
    Then the response header "Content-Type" should be "application/json"
    Then the response body should match JSON:
      """
      {
        "version": "{version}",
        "timezone": "UTC",
        "architecture": "ignore",
        "modules": ["api", "chromium", "convert", "libreoffice", "libreoffice-api", "pdf", "webhook"],
        "modules_additional_data": {
          "chromium": {
            "version": "ignore"
          },
          "libreoffice-api": {
            "version": "ignore",
            "lok_version": "ignore"
          },
          "pdf": {
            "litho_version": "ignore"
          }
        },
        "flags": {
          "api-bind-ip": "",
          "api-body-limit": "none",
          "api-correlation-id-header": "Gotenberg-Trace",
          "api-disable": "[]",
          "api-disable-download-from": "false",
          "api-disable-debug-route-telemetry": "true",
          "api-disable-health-check-route-telemetry": "true",
          "api-disable-root-route-telemetry": "true",
          "api-disable-version-route-telemetry": "true",
          "api-download-from-allow-list": "[.+]",
          "api-download-from-deny-list": "[]",
          "api-download-from-deny-private-ips": "false",
          "api-download-from-deny-public-ips": "false",
          "api-download-from-max-concurrency": "10",
          "api-download-from-max-entries": "none",
          "api-download-from-max-retry": "4",
          "api-download-from-outbound-deny": "[]",
          "api-download-from-outbound-deny-except": "[]",
          "api-enable-basic-auth": "false",
          "api-enable-debug-route": "true",
          "api-enable-system-routes-telemetry": "false",
          "api-port": "3000",
          "api-port-from-env": "",
          "api-root-path": "/",
          "api-start-timeout": "30s",
          "api-timeout": "30s",
          "api-tls-cert-file": "",
          "api-tls-key-file": "",
          "chromium-allow-file-access-from-files": "false",
          "chromium-allow-insecure-localhost": "false",
          "chromium-allow-list": "[.+]",
          "chromium-auto-start": "false",
          "chromium-clear-cache": "false",
          "chromium-clear-cookies": "false",
          "chromium-clear-storage": "false",
          "chromium-deny-list": "[^file:(?!//\\/tmp/).*]",
          "chromium-deny-private-ips": "false",
          "chromium-deny-public-ips": "false",
          "chromium-disable-javascript": "false",
          "chromium-disable-routes": "false",
          "chromium-disable-web-security": "false",
          "chromium-host-resolver-rules": "",
          "chromium-ignore-certificate-errors": "false",
          "chromium-idle-shutdown-timeout": "0s",
          "chromium-max-concurrency": "auto",
          "chromium-max-memory": "none",
          "chromium-max-queue-size": "none",
          "chromium-outbound-deny": "[]",
          "chromium-outbound-deny-except": "[]",
          "chromium-proxy-server": "",
          "chromium-restart-after": "100",
          "chromium-shared-browser-context": "false",
          "chromium-start-timeout": "20s",
          "convert-max-concurrency": "auto",
          "convert-max-memory": "1GiB",
          "convert-max-queue-size": "none",
          "gotenberg-build-debug-data": "true",
          "gotenberg-graceful-shutdown-duration": "auto",
          "libreoffice-auto-start": "false",
          "libreoffice-disable-routes": "false",
          "libreoffice-idle-shutdown-timeout": "0s",
          "libreoffice-max-memory": "auto",
          "libreoffice-max-queue-size": "none",
          "libreoffice-outbound-deny": "[]",
          "libreoffice-outbound-deny-except": "[]",
          "libreoffice-restart-after": "10",
          "libreoffice-start-timeout": "20s",
          "log-fields-prefix": "",
          "log-level": "info",
          "log-std-enable-gcp-fields": "false",
          "log-std-format": "auto",
          "outbound-deny": "[]",
          "outbound-deny-except": "[]",
          "outbound-enable-environment-proxy": "false",
          "pdf-allow-list": "[]",
          "pdf-deny-list": "[]",
          "pdf-deny-private-ips": "false",
          "pdf-deny-public-ips": "false",
          "pdf-disable-routes": "false",
          "pdf-disable-stages": "false",
          "pdf-enable-environment-proxy": "false",
          "pdf-max-concurrency": "auto",
          "pdf-max-embedded-file-bytes": "50MiB",
          "pdf-max-image-pixels": "100MP",
          "pdf-max-render-pixels": "50MP",
          "pdf-max-stream-bytes": "256MiB",
          "shared-max-memory": "auto",
          "webhook-allow-list": "[.+]",
          "webhook-client-timeout": "30s",
          "webhook-deny-list": "[]",
          "webhook-deny-private-ips": "false",
          "webhook-deny-public-ips": "false",
          "webhook-disable": "false",
          "webhook-max-retry": "4",
          "webhook-outbound-deny": "[]",
          "webhook-outbound-deny-except": "[]",
          "webhook-retry-max-wait": "30s",
          "webhook-retry-min-wait": "1s"
        }
      }
      """

  Scenario: GET /debug (Environment based timezone)
    Given I have a Gotenberg container with the following environment variable(s):
      | API_ENABLE_DEBUG_ROUTE | true             |
      | TZ                     | America/New_York |
    When I make a "GET" request to Gotenberg at the "/debug" endpoint
    Then the response status code should be 200
    Then the response header "Content-Type" should be "application/json"
    Then the response body should match JSON:
      """
      {
        "version": "{version}",
        "timezone": "America/New_York",
        "architecture": "ignore",
        "modules": ["api", "chromium", "convert", "libreoffice", "libreoffice-api", "pdf", "webhook"],
        "modules_additional_data": {
          "chromium": {
            "version": "ignore"
          },
          "libreoffice-api": {
            "version": "ignore",
            "lok_version": "ignore"
          },
          "pdf": {
            "litho_version": "ignore"
          }
        },
        "flags": {
          "api-bind-ip": "",
          "api-body-limit": "none",
          "api-correlation-id-header": "Gotenberg-Trace",
          "api-disable": "[]",
          "api-disable-download-from": "false",
          "api-disable-debug-route-telemetry": "true",
          "api-disable-health-check-route-telemetry": "true",
          "api-disable-root-route-telemetry": "true",
          "api-disable-version-route-telemetry": "true",
          "api-download-from-allow-list": "[.+]",
          "api-download-from-deny-list": "[]",
          "api-download-from-deny-private-ips": "false",
          "api-download-from-deny-public-ips": "false",
          "api-download-from-max-concurrency": "10",
          "api-download-from-max-entries": "none",
          "api-download-from-max-retry": "4",
          "api-download-from-outbound-deny": "[]",
          "api-download-from-outbound-deny-except": "[]",
          "api-enable-basic-auth": "false",
          "api-enable-debug-route": "true",
          "api-enable-system-routes-telemetry": "false",
          "api-port": "3000",
          "api-port-from-env": "",
          "api-root-path": "/",
          "api-start-timeout": "30s",
          "api-timeout": "30s",
          "api-tls-cert-file": "",
          "api-tls-key-file": "",
          "chromium-allow-file-access-from-files": "false",
          "chromium-allow-insecure-localhost": "false",
          "chromium-allow-list": "[.+]",
          "chromium-auto-start": "false",
          "chromium-clear-cache": "false",
          "chromium-clear-cookies": "false",
          "chromium-clear-storage": "false",
          "chromium-deny-list": "[^file:(?!//\\/tmp/).*]",
          "chromium-deny-private-ips": "false",
          "chromium-deny-public-ips": "false",
          "chromium-disable-javascript": "false",
          "chromium-disable-routes": "false",
          "chromium-disable-web-security": "false",
          "chromium-host-resolver-rules": "",
          "chromium-ignore-certificate-errors": "false",
          "chromium-idle-shutdown-timeout": "0s",
          "chromium-max-queue-size": "none",
          "chromium-max-concurrency": "auto",
          "chromium-max-memory": "none",
          "chromium-outbound-deny": "[]",
          "chromium-outbound-deny-except": "[]",
          "chromium-proxy-server": "",
          "chromium-restart-after": "100",
          "chromium-shared-browser-context": "false",
          "chromium-start-timeout": "20s",
          "convert-max-concurrency": "auto",
          "convert-max-memory": "1GiB",
          "convert-max-queue-size": "none",
          "gotenberg-build-debug-data": "true",
          "gotenberg-graceful-shutdown-duration": "auto",
          "libreoffice-auto-start": "false",
          "libreoffice-disable-routes": "false",
          "libreoffice-idle-shutdown-timeout": "0s",
          "libreoffice-max-memory": "auto",
          "libreoffice-max-queue-size": "none",
          "libreoffice-outbound-deny": "[]",
          "libreoffice-outbound-deny-except": "[]",
          "libreoffice-restart-after": "10",
          "libreoffice-start-timeout": "20s",
          "log-fields-prefix": "",
          "log-level": "info",
          "log-std-enable-gcp-fields": "false",
          "log-std-format": "auto",
          "outbound-deny": "[]",
          "outbound-deny-except": "[]",
          "outbound-enable-environment-proxy": "false",
          "pdf-allow-list": "[]",
          "pdf-deny-list": "[]",
          "pdf-deny-private-ips": "false",
          "pdf-deny-public-ips": "false",
          "pdf-disable-routes": "false",
          "pdf-disable-stages": "false",
          "pdf-enable-environment-proxy": "false",
          "pdf-max-concurrency": "auto",
          "pdf-max-embedded-file-bytes": "50MiB",
          "pdf-max-image-pixels": "100MP",
          "pdf-max-render-pixels": "50MP",
          "pdf-max-stream-bytes": "256MiB",
          "shared-max-memory": "auto",
          "webhook-allow-list": "[.+]",
          "webhook-client-timeout": "30s",
          "webhook-deny-list": "[]",
          "webhook-deny-private-ips": "false",
          "webhook-deny-public-ips": "false",
          "webhook-disable": "false",
          "webhook-max-retry": "4",
          "webhook-outbound-deny": "[]",
          "webhook-outbound-deny-except": "[]",
          "webhook-retry-max-wait": "30s",
          "webhook-retry-min-wait": "1s"
        }
      }
      """

  Scenario: GET /debug (No Debug Data)
    Given I have a Gotenberg container with the following environment variable(s):
      | GOTENBERG_BUILD_DEBUG_DATA | false |
      | API_ENABLE_DEBUG_ROUTE     | true  |
    When I make a "GET" request to Gotenberg at the "/debug" endpoint
    Then the response status code should be 200
    Then the response header "Content-Type" should be "application/json"
    Then the response body should match JSON:
      """
      {
        "version": "",
        "timezone": "",
        "architecture": "",
        "modules": null,
        "modules_additional_data": null,
        "flags": null
      }
      """

  Scenario: GET /debug (Gotenberg Trace)
    Given I have a Gotenberg container with the following environment variable(s):
      | API_ENABLE_DEBUG_ROUTE             | true |
      | API_ENABLE_SYSTEM_ROUTES_TELEMETRY | true |
    When I make a "GET" request to Gotenberg at the "/debug" endpoint with the following header(s):
      | Gotenberg-Trace | debug |
    Then the response status code should be 200
    Then the response header "Gotenberg-Trace" should be "debug"
    Then the Gotenberg container should log the following entries:
      | "correlation_id":"debug" |

  Scenario: GET /debug (Headers)
    Given I have a Gotenberg container with the following environment variable(s):
      | API_ENABLE_DEBUG_ROUTE | true |
    When I make a "GET" request to Gotenberg at the "/debug" endpoint with the following header(s):
      | Gotenberg-Trace | debug-headers |
    Then the response status code should be 200
    Then the response header "Gotenberg-Trace" should be "debug-headers"
    Then the response header "Gotenberg-Version" should be "{version}"

  Scenario: GET /debug (Basic Auth)
    Given I have a Gotenberg container with the following environment variable(s):
      | API_ENABLE_DEBUG_ROUTE            | true |
      | API_ENABLE_BASIC_AUTH             | true |
      | GOTENBERG_API_BASIC_AUTH_USERNAME | foo  |
      | GOTENBERG_API_BASIC_AUTH_PASSWORD | bar  |
    When I make a "GET" request to Gotenberg at the "/debug" endpoint
    Then the response status code should be 401

  Scenario: GET /foo/debug (Root Path)
    Given I have a Gotenberg container with the following environment variable(s):
      | API_ENABLE_DEBUG_ROUTE | true  |
      | API_ROOT_PATH          | /foo/ |
    When I make a "GET" request to Gotenberg at the "/foo/debug" endpoint
    Then the response status code should be 200
