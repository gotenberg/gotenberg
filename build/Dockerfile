# ARG instructions do not create additional layers. Instead, next layers will
# concatenate them. Also, we have to repeat ARG instructions in each build
# stage that uses them.
ARG GOLANG_VERSION=1.27.5

# ----------------------------------------------
# lok binary stage
# ----------------------------------------------
# lok converts documents with LibreOfficeKit. Its release binaries link
# against the LibreOfficeKit headers of the LibreOffice the final images
# install from trixie-backports, and need no newer glibc than Debian 13 has.
FROM debian:13-slim AS lok-binary-stage

# See https://github.com/gotenberg/lok/releases.
ARG LOK_VERSION=v0.0.25

RUN apt-get update -qq \
    && DEBIAN_FRONTEND=noninteractive apt-get install -y -qq --no-install-recommends ca-certificates curl \
    && rm -rf /var/lib/apt/lists/* \
    # The script verifies the checksum, then runs lok --version.
    && curl -fsSL --retry 5 "https://github.com/gotenberg/lok/releases/download/$LOK_VERSION/install.sh" \
    | LOK_VERSION="$LOK_VERSION" LOK_INSTALL_DIR=/home sh \
    && curl -fsSL --retry 5 -o /home/LICENSE "https://raw.githubusercontent.com/gotenberg/lok/$LOK_VERSION/LICENSE"

# ----------------------------------------------
# Gotenberg binary build stage
# ----------------------------------------------
FROM golang:$GOLANG_VERSION AS gotenberg-binary-stage

ARG GOTENBERG_VERSION=snapshot
ENV CGO_ENABLED=0

# Define the working directory outside of $GOPATH (we're using go modules).
WORKDIR /home

# Install module dependencies.
COPY go.mod go.sum ./

RUN go mod download \
    && go mod verify

# Copy the source code.
COPY cmd ./cmd
COPY pkg ./pkg

RUN go build -o gotenberg -ldflags "-s -w -X 'github.com/gotenberg/gotenberg/v9/cmd.Version=$GOTENBERG_VERSION'" cmd/gotenberg/main.go \
    && go build -o gotenberg-chromium -ldflags "-s -w -X 'github.com/gotenberg/gotenberg/v9/cmd.Version=$GOTENBERG_VERSION'" cmd/gotenberg-chromium/main.go \
    && go build -o gotenberg-libreoffice -ldflags "-s -w -X 'github.com/gotenberg/gotenberg/v9/cmd.Version=$GOTENBERG_VERSION'" cmd/gotenberg-libreoffice/main.go \
    && go build -o gotenberg-slim -ldflags "-s -w -X 'github.com/gotenberg/gotenberg/v9/cmd.Version=$GOTENBERG_VERSION'" cmd/gotenberg-slim/main.go

# The licenses travel with the binary. The full variant embeds the modules of
# every other.
COPY LICENSE /home/licenses/LICENSE
COPY build/collect-licenses.sh ./

RUN ./collect-licenses.sh ./gotenberg /home/licenses

# ----------------------------------------------
# Base image stage
# ----------------------------------------------
FROM debian:13-slim AS base-image-stage

ARG TIMEZONE=UTC
ENV TZ=$TIMEZONE


# ----------------------------------------------
# Common stage
# ----------------------------------------------
FROM base-image-stage AS common-stage

ARG GOTENBERG_USER_GID=1001
ARG GOTENBERG_USER_UID=1001

# APT_SNAPSHOT busts every layer below it when CI rotates the value, weekly.
# Without it a persistent build cache turns the unpinned "apt-get upgrade" into
# a cache hit and the published image keeps shipping the package versions that
# were current when the cache was first populated. Declaring it here covers
# every "apt-get upgrade" in the gotenberg, gotenberg-chromium and
# gotenberg-libreoffice targets too, since they branch from this stage.
ARG APT_SNAPSHOT=""

# Create a non-root user.
# All processes in the Docker container will run with this dedicated user.
RUN echo "apt snapshot: $APT_SNAPSHOT" \
    && groupadd --gid "$GOTENBERG_USER_GID" gotenberg \
    && useradd --uid "$GOTENBERG_USER_UID" --gid gotenberg --shell /bin/bash --home /home/gotenberg --no-create-home gotenberg \
    && mkdir /home/gotenberg \
    && chown gotenberg: /home/gotenberg

# Note: tini is a helper for reaping zombie processes.
RUN apt-get update -qq \
    && apt-get upgrade -yqq \
    && DEBIAN_FRONTEND=noninteractive apt-get install -y -qq --no-install-recommends \
        ca-certificates \
        tini \
        # Many users rely on curl for Docker health checks.
        curl \
        # Install fonts.
        # Essential metric-compatible fonts for LibreOffice layout fidelity (replaces MS Fonts).
        fonts-crosextra-carlito \
        fonts-liberation \
        fonts-liberation2 \
        # Reliable general-purpose fallback for Chromium.
        fonts-dejavu \
        # Unified CJK (Chinese, Japanese, Korean) support.
        fonts-noto-cjk \
        # Standard Emoji support.
        fonts-noto-color-emoji \
        # Tofu prevention.
        fonts-noto-core \
        # Symbol and ZapfDingbats substitutes (Standard Symbols PS, D050000L) for
        # the PDF stages, which draw form check marks with them.
        fonts-urw-base35 \
    # See https://github.com/nextcloud/docker/issues/380.
    && mkdir -p /usr/share/man/man1 \
    # Cleanup.
    && rm -rf /var/lib/apt/lists/* /tmp/* /var/tmp/*

# Support for arbitrary user IDs (OpenShift).
# See:
# https://github.com/gotenberg/gotenberg/issues/1049.
# https://docs.redhat.com/en/documentation/openshift_container_platform/4.15/html/images/creating-images#use-uid_create-images.
RUN usermod -aG root gotenberg \
    && chgrp -R 0 /home/gotenberg \
    && chmod -R g=u /home/gotenberg

# COPY instructions last to maximize cache reuse when only source code changes.

# Improve fonts subpixel hinting and smoothing.
# Credits:
# https://github.com/arachnys/athenapdf/issues/69.
# https://github.com/arachnys/athenapdf/commit/ba25a8d80a25d08d58865519c4cd8756dc9a336d.
COPY --link build/fonts.conf /etc/fonts/conf.d/100-gotenberg.conf

# Caladea 1.002 (crosextrafonts-20130214), the metric-compatible font for
# Cambria. Debian's fonts-crosextra-caladea (20200211) is a later redesign
# with other advances: Cambria text set in it breaks its lines elsewhere than
# in Microsoft Office.
COPY --link build/fonts/caladea/*.ttf /usr/share/fonts/truetype/crosextra/
COPY --link build/fonts/caladea/LICENSE /usr/share/doc/fonts-caladea/LICENSE

# Wine's Tahoma (wine-10.0), the metric-compatible font for Tahoma regular:
# the same advances and line height, under the family name Tahoma itself, so
# LibreOffice and Chromium both draw with it. Wine's tahomabd.ttf is left out:
# it sets the regular outlines at bold advances. Debian's fonts-wine is left
# out too: it also installs Wine's Symbol, Wingdings, Webdings and Marlett.
COPY --link build/fonts/wine-tahoma/tahoma.ttf /usr/share/fonts/truetype/wine-tahoma/
COPY --link build/fonts/wine-tahoma/COPYING.LIB build/fonts/wine-tahoma/SOURCE build/fonts/wine-tahoma/tahoma.sfd /usr/share/doc/fonts-wine-tahoma/

# Comic Relief 1.300, the metric-compatible font for Comic Sans MS: the same
# advances in regular and bold, and the same line height. Debian packages no
# release of it. build/fonts/aliases.conf points LibreOffice to it.
COPY --link build/fonts/comic-relief/*.ttf /usr/share/fonts/truetype/comic-relief/
COPY --link build/fonts/comic-relief/OFL.txt /usr/share/doc/fonts-comic-relief/OFL.txt
COPY --link build/fonts/aliases.conf /etc/fonts/conf.d/29-gotenberg-aliases.conf

# Until LibreOffice 27.2, a document that embeds a font makes the documents
# converted after it lose letters. This rule prevents it.
COPY --link build/fonts/document-fonts.conf /etc/fonts/conf.d/80-gotenberg-document-fonts.conf

# Gelasio 1.008, the metric-compatible font for Georgia: the same advances,
# and a line height closer to Georgia's than the fallback's, though not equal.
# Debian packages no release of it. Debian's fontconfig already pairs Georgia
# with it, so LibreOffice draws Georgia text with it; Chromium does not take
# that pair.
COPY --link build/fonts/gelasio/*.ttf /usr/share/fonts/truetype/gelasio/
COPY --link build/fonts/gelasio/OFL.txt /usr/share/doc/fonts-gelasio/OFL.txt

# Set default characterset encoding to UTF-8.
# See:
# https://github.com/gotenberg/gotenberg/issues/104
# https://github.com/gotenberg/gotenberg/issues/730
ENV LANG=C.UTF-8
ENV LC_ALL=C.UTF-8

# Capture backing-binary versions at build time so the running process reports
# them on traces without spawning the binaries at startup or per request.
# See pkg/gotenberg/buildversions.go. Chromium and LibreOffice are captured in
# the variant stages below, where they are installed.
ENV GOTENBERG_VERSIONS_DIR_PATH=/opt/gotenberg/versions

COPY --link build/capture-version.sh /opt/gotenberg/capture-version.sh

# OpenTelemetry defaults (noop - no telemetry overhead unless explicitly enabled).
ENV OTEL_TRACES_EXPORTER=none
ENV OTEL_METRICS_EXPORTER=none
ENV OTEL_LOGS_EXPORTER=none

# ----------------------------------------------
# Final stage: full (Chromium + LibreOffice)
# ----------------------------------------------
FROM common-stage AS gotenberg

ARG GOTENBERG_VERSION=snapshot
ARG GOTENBERG_USER_GID=1001
ARG GOTENBERG_USER_UID=1001

LABEL org.opencontainers.image.title="Gotenberg" \
    org.opencontainers.image.description="A Docker-based API for converting documents to PDF." \
    org.opencontainers.image.version="$GOTENBERG_VERSION" \
    org.opencontainers.image.authors="Julien Neuhart <neuhart.julien@gmail.com>" \
    org.opencontainers.image.documentation="https://gotenberg.dev" \
    org.opencontainers.image.source="https://github.com/gotenberg/gotenberg"

# Install Chromium's headless shell: the browser of Chromium's old headless
# mode, built from the same source as Chromium, without the browser UI. It
# converts with less CPU and memory than Chromium.
# It reads no policy file: Gotenberg hands it the certificates of the managed
# policies with certutil, from libnss3-tools.
RUN apt-get update -qq \
    && apt-get upgrade -yqq \
    && DEBIAN_FRONTEND=noninteractive apt-get install -y -qq --no-install-recommends chromium-headless-shell libnss3-tools \
    && rm -rf /var/lib/apt/lists/* /tmp/* /var/tmp/*

# Install LibreOffice.
RUN echo "deb http://deb.debian.org/debian trixie-backports main" >> /etc/apt/sources.list \
    && apt-get update -qq \
    && apt-get upgrade -yqq \
    && DEBIAN_FRONTEND=noninteractive apt-get install -y -qq --no-install-recommends \
        # Install Hyphenation for LibreOffice.
        # Credits: https://wiki.archlinux.org/title/LibreOffice.
        hyphen-af hyphen-as hyphen-be hyphen-bg hyphen-bn hyphen-ca hyphen-cs hyphen-da hyphen-de hyphen-el \
        hyphen-en-gb hyphen-en-us hyphen-eo hyphen-es hyphen-fr hyphen-gl hyphen-gu hyphen-hi hyphen-hr hyphen-hu \
        hyphen-id hyphen-is hyphen-it hyphen-kn hyphen-lt hyphen-lv hyphen-ml hyphen-mn hyphen-mr hyphen-nl \
        hyphen-no hyphen-or hyphen-pa hyphen-pl hyphen-pt-br hyphen-pt-pt hyphen-ro hyphen-ru hyphen-sk hyphen-sl \
        hyphen-sr hyphen-sv hyphen-ta hyphen-te hyphen-th hyphen-uk hyphen-zu \
        # LibreOffice needs this library, and trixie-backports has its data at
        # a version it refuses: take both from trixie.
        libexttextcat-2.0-0 \
    && DEBIAN_FRONTEND=noninteractive apt-get install -y -qq --no-install-recommends -t trixie-backports \
        libreoffice-writer libreoffice-calc libreoffice-impress libreoffice-draw libreoffice-math \
    # Cleanup.
    && rm -rf /var/lib/apt/lists/* /tmp/* /var/tmp/*

# COPY instructions last to maximize cache reuse.

# Copy the Gotenberg binary (full variant with all modules).
COPY --link --from=gotenberg-binary-stage /home/gotenberg /usr/bin/
COPY --link --from=gotenberg-binary-stage /home/licenses /usr/share/doc/gotenberg

# Copy lok.
COPY --link --from=lok-binary-stage /home/lok /usr/bin/lok
COPY --link --from=lok-binary-stage /home/LICENSE /usr/share/doc/lok/LICENSE

# Copy dictionnaries so that hyphens work on Chromium.
# See https://github.com/gotenberg/gotenberg/issues/1293.
COPY --link --chown="$GOTENBERG_USER_UID:$GOTENBERG_USER_GID" build/chromium-hyphen-data /opt/gotenberg/chromium-hyphen-data
COPY --link build/licenses/chromium-hyphen-data /usr/share/doc/chromium-hyphen-data

# Distrust the roots behind the compromised eMudhra intermediates. Chromium's
# root store still trusts emSign ECC Root CA - G3, and the headless shell has
# no component updater to fetch the CRLSet that rejects the chains.
# The policy lists, by SHA-256 fingerprint:
#   - emSign ECC Root CA - G3 86A1ECBA089C4A8D3BBE2734C612BA341D813E043CF9E8A862CD5C57A36BBE6B
#   - emSign Root TLS CA - G3 7DD78D5F4F13459A83DFF9ABBBA62EDBAF6F2D102BF257FD712F4D9F2746ED8D
#   - AAA Certificate Services D7A7A0FB5D7E2731D771E9484EBCDEF71D5F0C3E0A2948782BC83EE0EA699EF4
# Gotenberg reads the managed policies in place of the headless shell, and
# hands their certificates to every Chromium it starts.
# See https://emudhra.we-have-a-problem.com.
COPY --link build/chromium-policies /etc/chromium/policies/managed

# Debian's /usr/bin/chromium-headless-shell does not exec the binary, which
# would leave a shell between Gotenberg and Chromium. This one does.
COPY --link --chmod=755 build/chromium-headless-shell.sh /opt/gotenberg/chromium-headless-shell

ENV CHROMIUM_BIN_PATH=/opt/gotenberg/chromium-headless-shell
ENV CHROMIUM_MANAGED_POLICIES_DIR_PATH=/etc/chromium/policies/managed
ENV CERTUTIL_BIN_PATH=/usr/bin/certutil
ENV CHROMIUM_HYPHEN_DATA_DIR_PATH=/opt/gotenberg/chromium-hyphen-data
ENV LIBREOFFICE_BIN_PATH=/usr/lib/libreoffice/program/soffice.bin
ENV LOK_BIN_PATH=/usr/bin/lok

# The headless shell looks for its hyphenation dictionaries next to its binary.
# They sit in a directory named after their version: test fails the build if
# the link leads to none.
RUN ln -s "$CHROMIUM_HYPHEN_DATA_DIR_PATH"/*/ /usr/lib/chromium/hyphen-data \
    && test -f /usr/lib/chromium/hyphen-data/manifest.json

# Capture Chromium, LibreOffice and lok versions now that they are installed.
RUN bash /opt/gotenberg/capture-version.sh "$GOTENBERG_VERSIONS_DIR_PATH" chromium "$CHROMIUM_BIN_PATH" --version \
    && bash /opt/gotenberg/capture-version.sh "$GOTENBERG_VERSIONS_DIR_PATH" libreoffice-api "$LIBREOFFICE_BIN_PATH" --version \
    && bash /opt/gotenberg/capture-version.sh "$GOTENBERG_VERSIONS_DIR_PATH" lok "$LOK_BIN_PATH" --version

USER gotenberg
WORKDIR /home/gotenberg

# Print a page, so that no image ships a Chromium that starts but converts
# nothing: Chromium exits with 0 even then, hence the test. --no-sandbox and
# --no-zygote are Gotenberg's own switches.
RUN dir="$(mktemp -d)" \
    && HOME="$dir" timeout 300 "$CHROMIUM_BIN_PATH" --no-sandbox --no-zygote --disable-dev-shm-usage --user-data-dir="$dir" --print-to-pdf="$dir/check.pdf" "data:text/html,check" \
    && test -s "$dir/check.pdf" \
    && rm -rf "$dir"

# Default API port.
EXPOSE 3000

ENTRYPOINT [ "/usr/bin/tini", "--" ]
CMD [ "gotenberg" ]

# ----------------------------------------------
# Final stage: Chromium only
# ----------------------------------------------
FROM common-stage AS gotenberg-chromium

ARG GOTENBERG_VERSION=snapshot
ARG GOTENBERG_USER_GID=1001
ARG GOTENBERG_USER_UID=1001

LABEL org.opencontainers.image.title="Gotenberg (Chromium)" \
    org.opencontainers.image.description="A Docker-based API for converting documents to PDF — Chromium variant." \
    org.opencontainers.image.version="$GOTENBERG_VERSION" \
    org.opencontainers.image.authors="Julien Neuhart <neuhart.julien@gmail.com>" \
    org.opencontainers.image.documentation="https://gotenberg.dev" \
    org.opencontainers.image.source="https://github.com/gotenberg/gotenberg"

# Install Chromium's headless shell: the browser of Chromium's old headless
# mode, built from the same source as Chromium, without the browser UI. It
# converts with less CPU and memory than Chromium.
# It reads no policy file: Gotenberg hands it the certificates of the managed
# policies with certutil, from libnss3-tools.
RUN apt-get update -qq \
    && apt-get upgrade -yqq \
    && DEBIAN_FRONTEND=noninteractive apt-get install -y -qq --no-install-recommends chromium-headless-shell libnss3-tools \
        # fc-cache and fc-list, for an image that adds fonts to this one.
        # LibreOffice brings them to the full image.
        fontconfig \
        # Wingdings and Webdings substitute, which LibreOffice brings to the
        # other images.
        fonts-opensymbol \
    && rm -rf /var/lib/apt/lists/* /tmp/* /var/tmp/*

# COPY instructions last to maximize cache reuse.

# Copy the Gotenberg binary (Chromium variant, no LibreOffice modules).
COPY --link --from=gotenberg-binary-stage /home/gotenberg-chromium /usr/bin/gotenberg
COPY --link --from=gotenberg-binary-stage /home/licenses /usr/share/doc/gotenberg

# Copy dictionnaries so that hyphens work on Chromium.
# See https://github.com/gotenberg/gotenberg/issues/1293.
COPY --link --chown="$GOTENBERG_USER_UID:$GOTENBERG_USER_GID" build/chromium-hyphen-data /opt/gotenberg/chromium-hyphen-data
COPY --link build/licenses/chromium-hyphen-data /usr/share/doc/chromium-hyphen-data

# Distrust the roots behind the compromised eMudhra intermediates. Chromium's
# root store still trusts emSign ECC Root CA - G3, and the headless shell has
# no component updater to fetch the CRLSet that rejects the chains.
# The policy lists, by SHA-256 fingerprint:
#   - emSign ECC Root CA - G3 86A1ECBA089C4A8D3BBE2734C612BA341D813E043CF9E8A862CD5C57A36BBE6B
#   - emSign Root TLS CA - G3 7DD78D5F4F13459A83DFF9ABBBA62EDBAF6F2D102BF257FD712F4D9F2746ED8D
#   - AAA Certificate Services D7A7A0FB5D7E2731D771E9484EBCDEF71D5F0C3E0A2948782BC83EE0EA699EF4
# Gotenberg reads the managed policies in place of the headless shell, and
# hands their certificates to every Chromium it starts.
# See https://emudhra.we-have-a-problem.com.
COPY --link build/chromium-policies /etc/chromium/policies/managed

# Debian's /usr/bin/chromium-headless-shell does not exec the binary, which
# would leave a shell between Gotenberg and Chromium. This one does.
COPY --link --chmod=755 build/chromium-headless-shell.sh /opt/gotenberg/chromium-headless-shell

ENV CHROMIUM_BIN_PATH=/opt/gotenberg/chromium-headless-shell
ENV CHROMIUM_MANAGED_POLICIES_DIR_PATH=/etc/chromium/policies/managed
ENV CERTUTIL_BIN_PATH=/usr/bin/certutil
ENV CHROMIUM_HYPHEN_DATA_DIR_PATH=/opt/gotenberg/chromium-hyphen-data

# The headless shell looks for its hyphenation dictionaries next to its binary.
# They sit in a directory named after their version: test fails the build if
# the link leads to none.
RUN ln -s "$CHROMIUM_HYPHEN_DATA_DIR_PATH"/*/ /usr/lib/chromium/hyphen-data \
    && test -f /usr/lib/chromium/hyphen-data/manifest.json

# Capture the Chromium version now that it is installed.
RUN bash /opt/gotenberg/capture-version.sh "$GOTENBERG_VERSIONS_DIR_PATH" chromium "$CHROMIUM_BIN_PATH" --version

USER gotenberg
WORKDIR /home/gotenberg

# Print a page, so that no image ships a Chromium that starts but converts
# nothing: Chromium exits with 0 even then, hence the test. --no-sandbox and
# --no-zygote are Gotenberg's own switches.
RUN dir="$(mktemp -d)" \
    && HOME="$dir" timeout 300 "$CHROMIUM_BIN_PATH" --no-sandbox --no-zygote --disable-dev-shm-usage --user-data-dir="$dir" --print-to-pdf="$dir/check.pdf" "data:text/html,check" \
    && test -s "$dir/check.pdf" \
    && rm -rf "$dir"

# Default API port.
EXPOSE 3000

ENTRYPOINT [ "/usr/bin/tini", "--" ]
CMD [ "gotenberg" ]

# ----------------------------------------------
# Final stage: LibreOffice only
# ----------------------------------------------
FROM common-stage AS gotenberg-libreoffice

ARG GOTENBERG_VERSION=snapshot

LABEL org.opencontainers.image.title="Gotenberg (LibreOffice)" \
    org.opencontainers.image.description="A Docker-based API for converting documents to PDF — LibreOffice variant." \
    org.opencontainers.image.version="$GOTENBERG_VERSION" \
    org.opencontainers.image.authors="Julien Neuhart <neuhart.julien@gmail.com>" \
    org.opencontainers.image.documentation="https://gotenberg.dev" \
    org.opencontainers.image.source="https://github.com/gotenberg/gotenberg"

# Install LibreOffice.
RUN echo "deb http://deb.debian.org/debian trixie-backports main" >> /etc/apt/sources.list \
    && apt-get update -qq \
    && apt-get upgrade -yqq \
    && DEBIAN_FRONTEND=noninteractive apt-get install -y -qq --no-install-recommends \
        # Install Hyphenation for LibreOffice.
        # Credits: https://wiki.archlinux.org/title/LibreOffice.
        hyphen-af hyphen-as hyphen-be hyphen-bg hyphen-bn hyphen-ca hyphen-cs hyphen-da hyphen-de hyphen-el \
        hyphen-en-gb hyphen-en-us hyphen-eo hyphen-es hyphen-fr hyphen-gl hyphen-gu hyphen-hi hyphen-hr hyphen-hu \
        hyphen-id hyphen-is hyphen-it hyphen-kn hyphen-lt hyphen-lv hyphen-ml hyphen-mn hyphen-mr hyphen-nl \
        hyphen-no hyphen-or hyphen-pa hyphen-pl hyphen-pt-br hyphen-pt-pt hyphen-ro hyphen-ru hyphen-sk hyphen-sl \
        hyphen-sr hyphen-sv hyphen-ta hyphen-te hyphen-th hyphen-uk hyphen-zu \
        # LibreOffice needs this library, and trixie-backports has its data at
        # a version it refuses: take both from trixie.
        libexttextcat-2.0-0 \
    && DEBIAN_FRONTEND=noninteractive apt-get install -y -qq --no-install-recommends -t trixie-backports \
        libreoffice-writer libreoffice-calc libreoffice-impress libreoffice-draw libreoffice-math \
    # Cleanup.
    && rm -rf /var/lib/apt/lists/* /tmp/* /var/tmp/*

# COPY instructions last to maximize cache reuse.

# Copy the Gotenberg binary (LibreOffice variant, no Chromium modules).
COPY --link --from=gotenberg-binary-stage /home/gotenberg-libreoffice /usr/bin/gotenberg
COPY --link --from=gotenberg-binary-stage /home/licenses /usr/share/doc/gotenberg

# Copy lok.
COPY --link --from=lok-binary-stage /home/lok /usr/bin/lok
COPY --link --from=lok-binary-stage /home/LICENSE /usr/share/doc/lok/LICENSE

ENV LIBREOFFICE_BIN_PATH=/usr/lib/libreoffice/program/soffice.bin
ENV LOK_BIN_PATH=/usr/bin/lok

# Capture the LibreOffice and lok versions now that they are installed.
RUN bash /opt/gotenberg/capture-version.sh "$GOTENBERG_VERSIONS_DIR_PATH" libreoffice-api "$LIBREOFFICE_BIN_PATH" --version \
    && bash /opt/gotenberg/capture-version.sh "$GOTENBERG_VERSIONS_DIR_PATH" lok "$LOK_BIN_PATH" --version

USER gotenberg
WORKDIR /home/gotenberg

# Default API port.
EXPOSE 3000

ENTRYPOINT [ "/usr/bin/tini", "--" ]
CMD [ "gotenberg" ]

# ----------------------------------------------
# Final stage: slim (neither Chromium nor LibreOffice)
# ----------------------------------------------
FROM common-stage AS gotenberg-slim

ARG GOTENBERG_VERSION=snapshot

LABEL org.opencontainers.image.title="Gotenberg (slim)" \
    org.opencontainers.image.description="A Docker-based API for converting documents to PDF — slim variant, without Chromium nor LibreOffice." \
    org.opencontainers.image.version="$GOTENBERG_VERSION" \
    org.opencontainers.image.authors="Julien Neuhart <neuhart.julien@gmail.com>" \
    org.opencontainers.image.documentation="https://gotenberg.dev" \
    org.opencontainers.image.source="https://github.com/gotenberg/gotenberg"

# Install the Wingdings and Webdings substitute, which LibreOffice brings to the
# other images.
RUN apt-get update -qq \
    && DEBIAN_FRONTEND=noninteractive apt-get install -y -qq --no-install-recommends fonts-opensymbol \
    && rm -rf /var/lib/apt/lists/* /tmp/* /var/tmp/*

# Copy the Gotenberg binary (slim variant, no engine modules).
COPY --link --from=gotenberg-binary-stage /home/gotenberg-slim /usr/bin/gotenberg
COPY --link --from=gotenberg-binary-stage /home/licenses /usr/share/doc/gotenberg

USER gotenberg
WORKDIR /home/gotenberg

# Default API port.
EXPOSE 3000

ENTRYPOINT [ "/usr/bin/tini", "--" ]
CMD [ "gotenberg" ]

# ==============================================================
# Cloud Run variants
# ==============================================================

# ----------------------------------------------
# Cloud Run: full (Chromium + LibreOffice)
# ----------------------------------------------
FROM gotenberg AS gotenberg-cloudrun

USER root

# For security reasons, the non-root user gotenberg does not own the Tini binary by default.
# However, some providers like Cloud Run from Google Cloud cannot start a Docker container in that case.
# See https://github.com/gotenberg/gotenberg/issues/90#issuecomment-543551353.
RUN chown gotenberg: /usr/bin/tini

ENV API_PORT_FROM_ENV=PORT
ENV CHROMIUM_AUTO_START=true
ENV LIBREOFFICE_AUTO_START=true
ENV WEBHOOK_ENABLE_SYNC_MODE=true
# The second keeps the Google Cloud field names when LOG_STD_FORMAT is changed.
ENV LOG_STD_FORMAT=gcp
ENV LOG_STD_ENABLE_GCP_FIELDS=true

USER gotenberg

# ----------------------------------------------
# Cloud Run: Chromium only
# ----------------------------------------------
FROM gotenberg-chromium AS gotenberg-cloudrun-chromium

USER root

RUN chown gotenberg: /usr/bin/tini

ENV API_PORT_FROM_ENV=PORT
ENV CHROMIUM_AUTO_START=true
ENV WEBHOOK_ENABLE_SYNC_MODE=true
# The second keeps the Google Cloud field names when LOG_STD_FORMAT is changed.
ENV LOG_STD_FORMAT=gcp
ENV LOG_STD_ENABLE_GCP_FIELDS=true

USER gotenberg

# ----------------------------------------------
# Cloud Run: LibreOffice only
# ----------------------------------------------
FROM gotenberg-libreoffice AS gotenberg-cloudrun-libreoffice

USER root

RUN chown gotenberg: /usr/bin/tini

ENV API_PORT_FROM_ENV=PORT
ENV LIBREOFFICE_AUTO_START=true
ENV WEBHOOK_ENABLE_SYNC_MODE=true
# The second keeps the Google Cloud field names when LOG_STD_FORMAT is changed.
ENV LOG_STD_FORMAT=gcp
ENV LOG_STD_ENABLE_GCP_FIELDS=true

USER gotenberg

# ----------------------------------------------
# Cloud Run: slim
# ----------------------------------------------
FROM gotenberg-slim AS gotenberg-cloudrun-slim

USER root

RUN chown gotenberg: /usr/bin/tini

ENV API_PORT_FROM_ENV=PORT
ENV WEBHOOK_ENABLE_SYNC_MODE=true
# The second keeps the Google Cloud field names when LOG_STD_FORMAT is changed.
ENV LOG_STD_FORMAT=gcp
ENV LOG_STD_ENABLE_GCP_FIELDS=true

USER gotenberg

# ==============================================================
# AWS Lambda variants
# ==============================================================

# ----------------------------------------------
# AWS Lambda: full (Chromium + LibreOffice)
# ----------------------------------------------
FROM gotenberg AS gotenberg-aws-lambda

USER root

COPY --from=public.ecr.aws/awsguru/aws-lambda-adapter:1.1.0 /lambda-adapter /opt/extensions/lambda-adapter
COPY --link build/licenses/aws-lambda-adapter /usr/share/doc/aws-lambda-adapter

ENV AWS_LWA_PORT=3000
ENV AWS_LWA_READINESS_CHECK_PATH=/health
ENV AWS_LWA_INVOKE_MODE=buffered
ENV API_PORT_FROM_ENV=AWS_LWA_PORT
ENV WEBHOOK_ENABLE_SYNC_MODE=true

USER gotenberg

# ----------------------------------------------
# AWS Lambda: Chromium only
# ----------------------------------------------
FROM gotenberg-chromium AS gotenberg-aws-lambda-chromium

USER root

COPY --from=public.ecr.aws/awsguru/aws-lambda-adapter:1.1.0 /lambda-adapter /opt/extensions/lambda-adapter
COPY --link build/licenses/aws-lambda-adapter /usr/share/doc/aws-lambda-adapter

ENV AWS_LWA_PORT=3000
ENV AWS_LWA_READINESS_CHECK_PATH=/health
ENV AWS_LWA_INVOKE_MODE=buffered
ENV API_PORT_FROM_ENV=AWS_LWA_PORT
ENV WEBHOOK_ENABLE_SYNC_MODE=true

USER gotenberg

# ----------------------------------------------
# AWS Lambda: LibreOffice only
# ----------------------------------------------
FROM gotenberg-libreoffice AS gotenberg-aws-lambda-libreoffice

USER root

COPY --from=public.ecr.aws/awsguru/aws-lambda-adapter:1.1.0 /lambda-adapter /opt/extensions/lambda-adapter
COPY --link build/licenses/aws-lambda-adapter /usr/share/doc/aws-lambda-adapter

ENV AWS_LWA_PORT=3000
ENV AWS_LWA_READINESS_CHECK_PATH=/health
ENV AWS_LWA_INVOKE_MODE=buffered
ENV API_PORT_FROM_ENV=AWS_LWA_PORT
ENV WEBHOOK_ENABLE_SYNC_MODE=true

USER gotenberg

# ----------------------------------------------
# AWS Lambda: slim
# ----------------------------------------------
FROM gotenberg-slim AS gotenberg-aws-lambda-slim

USER root

COPY --from=public.ecr.aws/awsguru/aws-lambda-adapter:1.1.0 /lambda-adapter /opt/extensions/lambda-adapter
COPY --link build/licenses/aws-lambda-adapter /usr/share/doc/aws-lambda-adapter

ENV AWS_LWA_PORT=3000
ENV AWS_LWA_READINESS_CHECK_PATH=/health
ENV AWS_LWA_INVOKE_MODE=buffered
ENV API_PORT_FROM_ENV=AWS_LWA_PORT
ENV WEBHOOK_ENABLE_SYNC_MODE=true

USER gotenberg
