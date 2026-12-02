# Claude through OpenRouter: first live test

alux can authenticate with a bearer token, so it can reach Anthropic models
through OpenRouter's Anthropic-compatible endpoint. Unit tests cover the auth
headers, but nothing has been sent to OpenRouter for real yet. This page is the
checklist for the first live run.

Only Anthropic models are in scope. OpenRouter's Anthropic endpoint does not
support other vendors' models; those would need a second, OpenAI-format
provider adapter.

## Setup

```sh
export ANTHROPIC_BASE_URL=https://openrouter.ai/api   # not /api/v1, which doubles the path
export ANTHROPIC_AUTH_TOKEN=sk-or-...
export ALUX_MODEL=anthropic/claude-opus-5.5
export ALUX_ALIAS_MODEL=anthropic/claude-haiku-4.5
export ALUX_CONTEXT_WINDOW=1000000                    # in case model lookup fails, see below
```

The token replaces any `ANTHROPIC_API_KEY`, and alux drops the `x-api-key`
header when a token is set, so an old key left in the environment is harmless.

## What to check

Run one short session that edits a file and calls a few tools, then check:

1. **Requests land.** They show up on OpenRouter's Activity page with the model
   you set.
2. **Prompt caching works.** From the second call on, the token usage alux shows,
   or the cache columns on the Activity page, should show cache reads. If they
   stay at zero, every call pays full input price, about five times the cost.
   Fix this first.
3. **`/model` switches.** It looks the model up on `/v1/models`. If OpenRouter
   doesn't serve that, `/model` refuses every model, and the context gauge falls
   back to `ALUX_CONTEXT_WINDOW`.
4. **`/context` breakdown loads.** It calls `/v1/messages/count_tokens`, which
   may not exist on OpenRouter.
5. **Subagents run.** The curator and reviewer have `claude-sonnet-5-5` in the
   code (`internal/subagent/curator.go`, `internal/subagent/reviewer.go`).
   OpenRouter names it `anthropic/claude-sonnet-5.5`, so expect a model-not-found
   error from them.
6. **Thinking and tool calls behave as they do against Anthropic directly.**

## Known follow-ups

- Make the subagent models configurable, or map Anthropic IDs to OpenRouter's.
- Make model lookup non-fatal on `/model`, and give `/context` a fallback when
  count_tokens isn't served, if either fails in step 3 or 4.
- The model suggestions in `/model` (`internal/commands/commands.go`) use
  Anthropic's names.
