# Giving Claude a search box for its own past

I built a small tool that lets Claude Code search everything I ever said to it. It is three public repos, it runs locally, and it took an afternoon.

## The problem

Claude Code forgets. Every session starts empty. It has a memory feature, but that stores short notes written at the moment something seemed important. Three months later, the thing I need is the exact command, the error message or the reason we picked option B. That is never in the note.

I read [The Bitter Lesson for agent memory](https://hatchery.build/blog/the-bitter-lesson-for-agent-memory) and the idea stuck. Do not summarise when you write. Nobody knows yet which question the future will ask. Keep the raw log and search it when the question comes.

Claude Code already keeps that log. Every session is a JSONL file in `~/.claude/projects`. It just deletes them after 30 days, and it has no way to search them. So I fixed both.

## What I built

Three repos, one job each.

- [claude-history-mcp](https://github.com/woutersf/claude-history-mcp): one Go binary. It copies the transcripts into SQLite with full text search and offers four read-only tools to Claude: search, read, list and query.
- [claude-skill-history-hooks](https://github.com/woutersf/claude-skill-history-hooks): hooks that queue every prompt and reply. A hook only appends one line to a file, about 6 milliseconds, then a background worker does the indexing. The session never waits for the database.
- [claude-skill-history](https://github.com/woutersf/claude-skill-history): wires the tool into Claude and tells it, at the start of every session, to search the log before it guesses about past work.

No cloud, no network calls, no extra LLM calls. The database stays on my machine.

## What is worth indexing?

I did not want to guess, so I added a benchmark command. I wrote 32 questions from my own sessions of the last 90 days, each with a known answer, and compared what to index. Score is how often the right session shows up in the top 5.

| What is indexed | Hit rate | Decisions and explanations | Commands and errors | Size |
|---|---|---|---|---|
| Text only | 75% | 100% | 43% | 23 MB |
| Text and tool calls | 81% | 94% | 64% | 132 MB |
| Plus subagents | 81% | 94% | 64% | 140 MB |
| Plus thinking blocks | 81% | 94% | 64% | 140 MB |

Tool calls are worth the space, because "how did we fix that error" lives there. Thinking blocks add nothing, Claude Code stores them redacted. Subagents did not help on my questions, but they cost 8 MB, so they stay. 32 questions is a small sample, so read this as a sensible default, not science.

Indexing 1,500 sessions (2.3 GB of raw logs) took 10 seconds.

## Does it work?

I asked Claude "what did we decide about the repo names?" in the same session where I built this. It searched the log, found my answer from that morning and quoted it. No memory note involved.

## Install

```
curl -fsSL https://raw.githubusercontent.com/woutersf/claude-history-mcp/main/install.sh | sh
claude-history sync
/plugin marketplace add woutersf/woutersf-marketplace
/plugin install history@woutersf-marketplace
/plugin install history-hooks@woutersf-marketplace
```

Restart Claude Code and you are done.

## Things to know

The database holds everything you typed or pasted, secrets included. I did not add redaction. The file is local and only readable by you. Do not share it.

Search is by keyword, not by meaning. Distinctive words work best. Tool output is cut at 2000 characters per result.

## Try it and let me know

The code is MIT licensed. If it breaks on your setup, or you have a smarter way to rank the results, tell me or open a pull request.

- Original article: [The Bitter Lesson for agent memory](https://hatchery.build/blog/the-bitter-lesson-for-agent-memory)
- Server and indexer: [claude-history-mcp](https://github.com/woutersf/claude-history-mcp)
- Hooks plugin: [claude-skill-history-hooks](https://github.com/woutersf/claude-skill-history-hooks)
- Search and skill plugin: [claude-skill-history](https://github.com/woutersf/claude-skill-history)
- My plugin marketplace: [woutersf-marketplace](https://github.com/woutersf/woutersf-marketplace)
