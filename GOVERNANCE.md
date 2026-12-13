<a href="README.md"><img src="src/console/static/logo.svg" width="64" alt="Loopstrata"></a>

# Governance

Loopstrata is an open-source project under the [Apache License 2.0](LICENSE). It's at the design stage and has one
maintainer, so this is kept short. It should grow as the project does.

## Roles

| Role | Who | May |
|---|---|---|
| Contributor | Anyone | Open issues and pull requests, and review other people's |
| Maintainer | The people in [MAINTAINERS.md](MAINTAINERS.md) | Merge, release, and decide where the project goes |

Everyone follows the [code of conduct](CODE_OF_CONDUCT.md).

## Decisions

- **In the open.** Decisions are made in issues and pull requests, with the reasons written down. Security reports
  and conduct reports are the exceptions.
- **By agreement.** If maintainers can't agree, they vote: one vote each, and a simple majority decides.
- **Changes that need more notice:** the API's kinds and fields, the driver contract, and this document. They start as
  an issue that stays open for at least a week, so that others can object. With several maintainers, two must approve,
  from different employers where there are any.

While there's only one maintainer, that person decides, after the same notice.

## Becoming a maintainer

Someone who has contributed good work over time, in code, docs, drivers or reviews, can be nominated by a maintainer or
ask to be. The current maintainers decide by a simple majority, in a public pull request to MAINTAINERS.md.

Maintainers from other organizations are especially welcome: the project shouldn't depend on one company.

## Leaving

A maintainer can step down at any time. One who has been inactive for six months, or who breaks the code of conduct, can
be removed by a two-thirds vote of the other maintainers.

## No vendor comes first

Every provider is reached through the same [driver contract](docs/DRIVERS.md), whoever makes it. A field that only
one vendor's product could use doesn't belong in the API, and a maintainer's employer gets no say that others don't have.

## Changing this document

By pull request, as above. With several maintainers, two-thirds must approve.
