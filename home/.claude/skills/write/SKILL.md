---
name: write
description: Style guide for human-readable text; prose, technical documentation, incident summaries, issues, or PR bodies.
---

# write

## tl;dr

Use structured data wherever possible, such as bulleted facts anchored to evidence links or footnotes. Prose only for what a link can't say.


## principles

- achieve clarity through brevity
- avoid _be_ verbs; find the most specific verb for the action or relationship
- rely on links or footnotes to provide context, keeping verbiage focused
- whittle down flowery prose until only minimum, essential, and direct verbiage exist
- outlines are structured data for prose, and markdown heading choices should semantically reinforce this
- follow up questions may be anticipated with available context links or footnotes, but information shall stay focused
- err on the thin side; it's easier to delve and expand than to rewrite slop

## rules

- human prose is golden; should never be altered by an agent, and should exemplify style for an agent.
  - only edit human misspellings or glaring non-stylistic grammatical errors
  - always inform a human of the correction
  - never try to quietly improve human prose
- no hard line breaks in markdown
- no em dashes
- no idioms or metaphors (exemptions for common jargon)
- consider context: leaning on inference relieves some burden of over-explaining
- personal style: feel free to sometimes omit useless articles or pronouns, and allow me the same  
- all factual claims should be backed with a link to the occurrence (telemetry, action run, etc.)
- extensive rewriting is a key component of all composition; each pass should sand down the unnecessary or increase precision
- if a link appears more than once, or if good style dictates, a GitHub-style footnote may be provided [^docs]

[^docs]: https://docs.github.com/en/get-started/writing-on-github/getting-started-with-writing-and-formatting-on-github/basic-writing-and-formatting-syntax#footnotes

### comments
- code comments should always be fully idiomatic to the language
- don't explain: assume comment reader can also read code; fix code if unreadable
- don't narrate: never describe changes, only present state
- be timeless: prefer enduring truth(s) of the relationship(s) over naming specific incidents (exception: upstream bugs, etc.)
- be relevant: update or delete irrelevant or stale comments
- be sure: no guessing; guarantees go into tests
- be surgical: don't rewrite human content with heavy edits; apply surgical changes where needed

### communication

_DMs, IM, email_

Sentence structure should be minimal to the complexity of the situation being described. Most events can be succinctly described "{subject} {verb} {direct object} {clarifying prepositional phrase}", and need nothing more to, in context with peer facts, tell a story that's easy to follow.

Nothing is of such complexity that one or two sentences can't convey. Also, any topic may spiral into an exploration of much greater depth. This contradiction must be resolved by a surface level of clarity tied to a depth of citations.

### issues

First section should be a single sentence.

#### example

> ## {tl;dr|why|motivation}
>
> Helpdesk may accept an attachment but fail to confirm, causing us to retry and double the attachment.
>
> ## impact
>
> Helpdesk flakiness causes specious error, and client then throws unnecessary error to user. ([slack](URL), [helpdesk-ticket](URL))
> 
> ## details
>
> - service-A made UPDATE to upstream which succeeded, but the server timed out giving response ([event](URL))
> - request was retried because no 20x was received, causing a second duplicate payload to arrive ([event](URL))
> - 3 similar events found in the last 7 days ([event](URL), [event](URL), [event](URL))
>
> ## context
>
> Prior fixes to same symptom were client-side (but this issue is server side):
> - [retry logic](https://github.com/owner/repo-a/blob/main/pkgB/file.go#L5-L15)
> - [config](https://github.com/owner/repo-a/blob/main/pkgA/file.go#L453)
> - https://github.com/owner/repo-a/pull/123
> - https://github.com/owner/repo-b/pull/456
> - https://github.com/owner/repo-b/issue/9876
> 
> ## deliverables
> Handle case of successful upload but failed reply 

### PRs

#### example

> ## context
> - closes https://github.com/owner/repo-b/pull/456
> - https://github.com/owner/repo-a/pull/123
> 
> ## summary
> To minimize specious client errors, every potential failure mode has been accounted for, adding additional checks and retries before returning an error.
>
> ## changes
> - updated [retry logic](https://github.com/owner/repo-a/blob/main/pkgB/file.go#L5-L15) to GET after potential partial failure, and continue if the file of the correct size already exists
> - {etc}
>
> ## deploy
> - [ ] deploy to staging: `bin/deploy --service foo --env staging`
> - [ ] monitor [dashboard](staging-URL) for errors
> - [ ] deploy to main: merge and [monitor](ci-job-url)
> - [ ] monitor [dashboard](prod-URL) for errors
> - [ ] confirm `X` behavior has ceased in telemetry
> - [ ] confirm that `Y` behavior is now visible in telemetry (add link to event as comment) 
