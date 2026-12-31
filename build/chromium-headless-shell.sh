#!/bin/sh
# Starts Chromium's headless shell in place of this script, so that Gotenberg
# watches and signals the browser itself.
#
# On arm/v7, Debian ships the shell as hundreds of libraries, and one of them
# replaces malloc. The shell doesn't list it among its direct dependencies: the
# C library's malloc comes first, the two mix, and Chromium crashes on the
# first page. Preloading that library puts it first. It has no file on the
# other platforms, where Debian ships one binary.

for lib in /usr/lib/chromium/*_allocator_shim.so; do
  if [ -e "$lib" ]; then
    export LD_PRELOAD="$lib"
  fi
done

exec /usr/lib/chromium/chromium-headless-shell "$@"
