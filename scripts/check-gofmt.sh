#!/bin/sh
set -eu

files=$(gofmt -l server)
if [ -n "$files" ]; then
    printf 'Run gofmt on:\n%s\n' "$files" >&2
    exit 1
fi
