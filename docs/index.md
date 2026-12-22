# code-review-server

![Web client pull request list](img/bun-client-list.png)

![Web client review](img/bun-review.png)

![Emacs client review](img/emacs-review.png)

code-review-server is a service which runs highly configurable workflows to load code reviews which you are interested into easily managed customizable interfaces.

## Documentation Sections

- [Clients](clients.md): Information on using the bundled Web, Emacs and TUI clients and the Chrome extension, and the other clients built on the protocol.
- [Command-Line Interface](cli.md): Query the database directly without starting the RPC server using CLI flags.
- [Configuration](configuration.md): Detailed guide on `codereviewserver.toml` configuration, including workflows and general settings.
- [Filters](filters.md): Learn how to filter PRs in your workflows with powerful query options.
- [Plugins](plugins.md): Extend the server's functionality with custom plugins or use the included AI-powered ones.
- [Reviewing Code](reviewing.md): Learn about the fast, cached, and LSP-integrated review process, including how to set up [diff-lsp](reviewing.md#setting-up-diff-lsp) and diff-lsp.el.
- [MCP Server](mcp.md): Let coding agents on your machine read your reviews, run plugins and write local comments.
- [JSON-RPC Protocol](protocol.md): The full specification of the JSON-RPC API used by clients.
- [Building Clients](building_clients.md): Guide for developers wishing to create new clients for Code Review Server.

## Quickstart

1.  **Clone the repository**

[Repo](https://www.github.com/C-Hipple/code-review-server)

2.  **Configure environment**

    Create your config at `~/.config/codereviewserver.toml` (see [Configuration](configuration.md)).

    ```bash
    export CRS_GITHUB_TOKEN="Github Token"  # Required.
    export GEMINI_API_KEY="Gemini Token"  # Only for plugins and AI features on the gemini provider.
    export OPENROUTER_API_KEY="OpenRouter Key"  # Only for AI features and plugins configured to use the openrouter provider.
    ```

    Minimal `~/.config/codereviewserver.toml`:
    ```toml
    Repos = ["owner/repo"]
    GithubUsername = "your-username"
    AutoWorktree = true

    [[Workflows]]
    WorkflowType = "SyncReviewRequestsWorkflow"
    Name = "My PRs"
    Filters = ["FilterMyPRs"]
    SectionTitle = "PRs to Review"

    [[Workflows]]
    WorkflowType = "SyncReviewRequestsWorkflow"
    Name = "PRs to Review"
    Filters = ["FilterNotDraft", "FilterMyReviewRequested"]
    SectionTitle = "PRs to Review"

    [[Plugins]]
    Name = "Summarize Diff"
    Command = "summarize_diff"
    IncludeDiff = true
    IncludeHeaders = true
    IncludeComments = true
    ```

3.  **Install Server**

    >  Alternatively, use Docker Compose to run steps 3 and 4 containerized with `docker compose up`.

    ```bash
    go install ./...
    ```

    This installs the server binary (`crs`) and the included plugins to your `$GOPATH/bin`.

4.  **Run a Client**

    See [Clients](clients.md) for detailed instructions on running the Web or Emacs clients.

    **Web Client (Brief):**
    ```bash
    cd bun_client
    bun install && bun run build
    bun start
    ```

    **Emacs Client (Brief):**
    Evaluate `client.el/crs-client.el` and run `(crs-start-server)`.

    **TUI Client (Brief):**
    ```bash
    cargo install --path tui_client
    crs-tui
    ```
