### Fixed

- The daily images are built also when a merge comes shortly before: [images.yaml](.github/workflows/images.yaml) waits for the commit's checks, and a new merge to `main` no longer cancels them.
