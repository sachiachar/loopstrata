### Fixed

- The daily scan for known flaws no longer reports CVE-2025-24362 in `github/codeql-action` 4.39.7, which doesn't have it. The scan now also reads the end of a range of versions where GitHub writes it in a field of its own ([#436](https://github.com/sachiachar/loopstrata/issues/436)).
