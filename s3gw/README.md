s3gw
====

s3gw is a minimal gateway implementation for Ceph RGW API.

Environment variables
---------------------

- `BUCKET_HOST`: object bucket API endpoint host
- `BUCKET_PORT`: object bucket API endpoint port
- `BUCKET_NAME`: object bucket name
- `BUCKET_REGION`: object bucket region
- `AWS_ACCESS_KEY_ID`: access key ID
- `AWS_SECRET_ACCESS_KEY`: access key secret

`BUCKET_HOST`, `BUCKET_NAME`, `AWS_ACCESS_KEY_ID` and `AWS_SECRET_ACCESS_KEY` are required. `BUCKET_PORT` and `BUCKET_REGION` are optional.

Options
-------

- `--listen`: addr:port to listen to (passed to http.Server.Addr)
- `--use-path-style`: use path-style bucket name
- `--hosts-allow`: subnets allowed to access to this gw, separated by comma
- `--hosts-deny`: subnets denied to access to this gw, separated by comma
  - note: `--hosts-allow` and `--hosts-deny` control access to `/bucket/` only. `/health` and `/metrics` accept access from everywhere.
- `--read-timeout`: read timeout for each request (passed to http.Server.ReadTimeout). The default is 30s.

Shutdown
--------

When s3gw receives SIGINT or SIGTERM, it immediately stops accepting new connections, waits for in-flight requests to complete without timeout, and exits with status 0.

If you need to keep accepting requests until the Pod is removed from the Service endpoints, use `lifecycle.preStop` of the Pod.

Supported API
-------------

Unless otherwise stated, only `GET` method is supported. Other methods may return `405 Method not Allowed` or work as of `GET`.

### `/health`: health endpoint

It returns the health status of this GW.

note: it does not return the health status of the upstream S3 API.

### `/metrics`: metrics endpoint

In addition to standard promhttp metrics which begin with `go_` and `promhttp_`,  it returns the following metrics:

- `s3gw_request_count_total` counter
- `s3gw_request_duration_seconds` histogram

both of those metrics have the following labels:

- `code`: HTTP status code
- `method`: HTTP request method
- `handler`: request handler type. `"list"` for bucket objects listing requests or `"object"` for bucket objects operation.

### `/bucket/`: bucket objects listing

It returns the list of objects stored in the bucket as the following JSON format:

```json
{
    "objects": [
        {
            "key": "some_object",
            "size": 123,
            "last-modified": "2023-12-03T04:05:06.789Z",
            "etag": "\"0123456789abcdef-12\""
        },
        {
            "key": "another_object",
            "size": 789,
            "last-modified": "2023-09-08T07:06:05.432Z",
            "etag": "\"fedcba9876543210-98\""
        },
    ]
}
```

If there are no objects, `objects` is empty array `[]`, not `null`.

### `/bucket/<object-key>`: bucket objects operation

As with S3 API, `<object-key>` is not a path-style string. i.e. `/bucket/foo` and `/bucket//foo` represent different objects.

#### `GET`/`PUT`/`DELETE` methods

You can `GET`/`PUT`/`DELETE` objects.

In case of `GET` method, the following HTTP response header fields are returned:

- `Content-Length`
- `ETag`
- `Last-Modified`

Restrictions
------------

This software is originally designed to proxy requests to Ceph RGW. It may not work with real Amazon S3.

Changes in 1.1.0
----------------

s3gw no longer depends on [cybozu-go/well](https://github.com/cybozu-go/well), and the following features provided by it have been removed:

- `--logfile`, `--loglevel` and `--logformat` options. Specifying them is an error.
- HTTP access logs.
- Request ID handling, including the `REQUEST_ID_HEADER` environment variable.
- The delay of the shutdown after receiving a signal, including the `CANCELLATION_DELAY_SECONDS` environment variable.

The cancellation of HTTP requests follows the standard `net/http` behavior: a request and the S3 API requests made for it are canceled when the client connection is closed or reading the request fails (e.g. `--read-timeout` expires), but not by the shutdown.

Logs are written to stderr in JSON format by the standard `log/slog` package instead of [cybozu-go/log](https://github.com/cybozu-go/log).
