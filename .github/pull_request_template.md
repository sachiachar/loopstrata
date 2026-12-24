<!-- Keep it short and plain. Write "None" where nothing applies, and don't delete a heading: reviewers, people and agents alike, look for each one. -->

## What and why

<!-- What is different once this is merged, and which problem it solves.
     Then the issue's number, such as "Fixes #12". Every change has an issue, also one to a document or the website. None yet? Open it first, but never for a vulnerability:
     https://github.com/sachiachar/loopstrata/blob/main/CONTRIBUTING.md#from-an-issue-to-a-release -->

Fixes #

## Where to look

<!-- The files that matter, most important first, and what to check in each. Name what can be skipped, such as generated files. -->

| File | What to check |
|---|---|
|  |  |

## What could go wrong

<!-- What this could break, and who would notice. Say if resources, drivers or commands that work today need a change. -->

**Security:** <!-- Does it change who an agent acts as, its rights, its keys, what it can reach, or what keeps Orgs apart? How? -->

## Tested

<!-- The exact commands and their results. Then what you did NOT test: reviewers rely on it. -->

- Ran:
- Not tested:

## Before you ask for a review

- [ ] It does one thing, and I've read the whole diff.
- [ ] Each new rule has a test, including what it must refuse.
- [ ] The docs match, and `uv run python src/schema/generate.py --check` passes.
- [ ] The [design pages](https://github.com/sachiachar/loopstrata/blob/main/docs/design/index.html) match what is built after this change, or it doesn't affect them.
- [ ] It adds [its changelog entry](https://github.com/sachiachar/loopstrata/blob/main/CONTRIBUTING.md#the-changelog) as a new file in `changes/`, named after the branch.
- [ ] It needs no [decision file](https://github.com/sachiachar/loopstrata/blob/main/docs/decisions/README.md#when-a-change-needs-a-file), or I say here which decision a maintainer must write down.
- [ ] It holds no secrets, and no real customer's data.
- [ ] Each commit is signed off ([why](https://github.com/sachiachar/loopstrata/blob/main/CONTRIBUTING.md#signing-off-your-commits)).

**AI used:** <!-- "No", or which tool and for what. -->
