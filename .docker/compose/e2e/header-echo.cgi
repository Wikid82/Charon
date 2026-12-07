#!/bin/sh
# Header echo CGI for the upstream-headers E2E service (GitHub #1395).
#
# Served by busybox httpd at /cgi-bin/h. Prints every HTTP_* variable the proxy
# forwarded (sorted, one NAME=value per line), then the request body length.
# CONTENT_LENGTH bounds the read so a request without a body never blocks on stdin.

printf 'Content-Type: text/plain\r\n\r\n'
env | grep '^HTTP_' | sort
body_length=$(head -c "${CONTENT_LENGTH:-0}" | wc -c | tr -d ' ')
printf 'BODY_LENGTH=%s\n' "$body_length"
