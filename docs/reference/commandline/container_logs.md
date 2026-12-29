# logs

<!---MARKER_GEN_START-->
Fetch the logs of a container

### Aliases

`docker container logs`, `docker logs`

### Options

| Name                                               | Type     | Default | Description                                                                                        |
|:---------------------------------------------------|:---------|:--------|:---------------------------------------------------------------------------------------------------|
| [`--details`](#details)                            | `bool`   |         | Show extra details provided to logs                                                                |
| [`-f`](#follow), [`--follow`](#follow)             | `bool`   |         | Follow log output                                                                                  |
| [`--since`](#since)                                | `string` |         | Show logs since timestamp (e.g. `2013-01-02T13:23:37Z`) or relative (e.g. `42m` for 42 minutes)    |
| [`-n`](#tail), [`--tail`](#tail)                   | `string` | `all`   | Number of lines to show from the end of the logs                                                   |
| [`-t`](#timestamps), [`--timestamps`](#timestamps) | `bool`   |         | Show timestamps                                                                                    |
| [`--timezone`](#timezone)                          | `string` |         | Show timestamps in the specified time zone (e.g. Asia/Taipei or Local)                             |
| [`--until`](#until)                                | `string` |         | Show logs before a timestamp (e.g. `2013-01-02T13:23:37Z`) or relative (e.g. `42m` for 42 minutes) |


<!---MARKER_GEN_END-->

## Description

The `docker logs` command batch-retrieves logs present at the time of execution.

For more information about selecting and configuring logging drivers, refer to
[Configure logging drivers](https://docs.docker.com/engine/logging/configure/).

## Examples

### <a name="follow"></a> Stream log output  (-f, --follow)

The `docker logs --follow` command will continue streaming the new output from
the container's `STDOUT` and `STDERR`.

### <a name="tail"></a> Retrieve the last logs (-n, --tail)

Passing a negative number or a non-integer to `--tail` is invalid and the
value is set to `all` in that case.


### <a name="timestamps"></a> Retrieve logs with timestamps (-t, --timestamps)

The `docker logs --timestamps` command will add an [RFC3339Nano timestamp](https://pkg.go.dev/time#RFC3339Nano)
, for example `2014-09-16T06:17:46.000000000Z`, to each
log entry. To ensure that the timestamps are aligned the
nano-second part of the timestamp will be padded with zero when necessary.

### <a name="timezone"></a> Display timestamps in a specific time zone (--timezone)

Use `--timezone` to show timestamps in an IANA time zone available on the
client, such as `Asia/Taipei` or `America/New_York`. Use `Local` for the
client's local time zone. This option implies `--timestamps`.

```console
$ docker logs --timezone Asia/Taipei my-app
2026-01-02T01:30:00.000000000+08:00 Ready
```

The client converts the timestamp of each log entry using the offset in effect
at that instant. The option leaves the message, stored logs, and interpretation
of `--since` and `--until` unchanged.

For containers with a TTY, the stream has no record boundaries. The client
converts only timestamps at the start of a line so that timestamps in the
application's own output are preserved.

### <a name="details"></a> Retrieve logs with additional attributes (--details)

The `docker logs --details` command will add on extra attributes, such as
environment variables and labels, provided to `--log-opt` when creating the
container.

### <a name="since"></a> Retrieve logs generated since a specific point in time (--since)

The `--since` option shows only the container logs generated after
a given date. You can specify the date as an RFC 3339 date, a UNIX
timestamp, or a Go duration string (e.g. `1m30s`, `3h`). Besides RFC3339 date
format you may also use RFC3339Nano, `2006-01-02T15:04:05`,
`2006-01-02T15:04:05.999999999`, `2006-01-02T07:00`, and `2006-01-02`. The local
timezone on the client will be used if you do not provide either a `Z` or a
`+-00:00` timezone offset at the end of the timestamp. When providing Unix
timestamps enter seconds[.nanoseconds], where seconds is the number of seconds
that have elapsed since January 1, 1970 (midnight UTC/GMT), not counting leap
seconds (aka Unix epoch or Unix time), and the optional .nanoseconds field is a
fraction of a second no more than nine digits long. You can combine the
`--since` option with either or both of the `--follow` or `--tail` options.


### <a name="until"></a> Retrieve logs until a specific point in time (--until)

In order to retrieve logs before a specific point in time, run:

```console
$ docker run --name test -d busybox sh -c "while true; do $(echo date); sleep 1; done"
$ date
Tue 14 Nov 2017 16:40:00 CET
$ docker logs -f --until=2s test
Tue 14 Nov 2017 16:40:00 CET
Tue 14 Nov 2017 16:40:01 CET
Tue 14 Nov 2017 16:40:02 CET
```
