# The documentation at carrel.zyx.tw/docs (#1752): the release's own binary in
# its read-only mode. It has no configuration, no secret and no database. The
# release workflow puts the binary beside this file.
FROM --platform=linux/amd64 gcr.io/distroless/static-debian12:nonroot
COPY carrel /usr/local/bin/carrel
EXPOSE 8080
ENTRYPOINT ["/usr/local/bin/carrel", "-docs", "-listen", ":8080"]
