### Added

- The daily check of known flaws also scans the published images with Trivy: the newest release and the newest daily images, for each platform. It fails if an image has a flaw that isn't in [VULNERABILITIES.md](docs/VULNERABILITIES.md) or is open, and if it can't scan an image.
