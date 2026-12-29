# context ls

<!---MARKER_GEN_START-->
List contexts

### Aliases

`docker context ls`, `docker context list`

### Options

| Name                  | Type     | Default | Description                                                                                                                                                                                                                                                                                                                                                                                                                          |
|:----------------------|:---------|:--------|:-------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------|
| [`--format`](#format) | `string` |         | Format output using a custom template:<br>'table':            Print output in table format with column headers (default)<br>'table TEMPLATE':   Print output in table format using the given Go template<br>'json':             Print in JSON format<br>'TEMPLATE':         Print output using the given Go template.<br>Refer to https://docs.docker.com/go/formatting/ for more information about formatting output with templates |
| `-q`, `--quiet`       | `bool`   |         | Only show context names                                                                                                                                                                                                                                                                                                                                                                                                              |


<!---MARKER_GEN_END-->

## Examples

Use `docker context ls` to print all contexts. The currently active context is
indicated with an `*`:

```console
$ docker context ls

NAME                DESCRIPTION                               DOCKER ENDPOINT                      ORCHESTRATOR
default *           Current DOCKER_HOST based configuration   unix:///var/run/docker.sock          swarm
production                                                    tcp:///prod.corp.example.com:2376
staging                                                       tcp:///stage.corp.example.com:2376
```

### <a name="format"></a> Format the output (--format)

The `--format` option accepts a Go template with the following fields.

| Field             | Description                                   |
|:------------------|:----------------------------------------------|
| `.Name`           | Context name                                  |
| `.Current`        | Whether this is the current context           |
| `.Description`    | Context description                           |
| `.DockerEndpoint` | Docker endpoint                               |
| `.Error`          | Error encountered when loading the context    |

To show only names and descriptions by default, set `contextsFormat` in
`~/.docker/config.json`.

```json
{
  "contextsFormat": "table {{.Name}}\\t{{.Description}}"
}
```

Use `docker context ls --format table` to restore the standard table for a
single invocation. The `--quiet` flag always prints only context names.
