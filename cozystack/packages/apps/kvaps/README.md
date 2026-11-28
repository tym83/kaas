# kvaps

Virtual platform engineer kvaps: site, chat, blog, skill and MCP. Wraps the
[kaas Helm chart](../../../../charts/kaas) and exposes it on the tenant host.

## Parameters

### Chat model

| Name         | Description                                                                                                                                    | Type     | Value         |
| ------------ | ---------------------------------------------------------------------------------------------------------------------------------------------- | -------- | ------------- |
| `chat`       | Chat model.                                                                                                                                    | `object` | `{}`          |
| `chat.mode`  | external: an OpenAI-compatible server at url; bundled: gpt-oss-20b on llama.cpp inside the app (CPU, about 13 GiB of RAM and a 40 GiB volume). | `string` | `external`    |
| `chat.url`   | Base URL of the external model, e.g. http://llm-gptoss.tenant-kaas.svc:8080. Required when mode is external.                                   | `string` | `""`          |
| `chat.model` | Model name sent to the server.                                                                                                                 | `string` | `gpt-oss-20b` |
| `guard`      | Run the Llama Guard 3 1B classifier in front of and behind the chat model.                                                                     | `bool`   | `true`        |


### Agent

| Name        | Description                                                                                                                 | Type     | Value   |
| ----------- | --------------------------------------------------------------------------------------------------------------------------- | -------- | ------- |
| `writer`    | none: the chat model writes everything and the blog stays off; kimi-cli: the Kimi Code CLI, logged in once with kimi-login. | `string` | `none`  |
| `githubOrg` | GitHub org whose public repositories the agent watches. Empty: the built-in default repositories.                           | `string` | `""`    |
| `blog`      | Short deep-dive blog posts about twice a week. Needs a writer.                                                              | `bool`   | `false` |


### Resources

| Name              | Description                                                                             | Type     | Value   |
| ----------------- | --------------------------------------------------------------------------------------- | -------- | ------- |
| `resourcesPreset` | Sizing of the site, the agent and the guard (the bundled model has its own fixed size). | `string` | `small` |
| `storageClass`    | StorageClass for the data and model volumes. Empty: the cluster default.                | `string` | `""`    |
| `host`            | Hostname for external access. Empty: the app name as a subdomain of the tenant host.    | `string` | `""`    |

