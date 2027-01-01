### Fixed

- A pull request that changes only documents now runs the tests that read them, such as those of the examples and of the links in the skills. Before, GitHub skipped them, so a mistake could reach `main` ([#368](https://github.com/sachiachar/loopstrata/issues/368)).
