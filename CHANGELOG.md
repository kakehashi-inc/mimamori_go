# Changelog

All notable changes to this project will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/),
and this project adheres to [Semantic Versioning](https://semver.org/).

## [Unreleased]

## [0.1.2] - 2026-12-03

### Changed

- Creating an account (`central init-admin`, `ctl accounts create`) no longer asks for a password: one is generated and shown.
- `--json` is written after the command: `mimamori ctl agents list --json`. Commands that have nothing to show as data do not accept it.
- Log lines start with the date, time and level: `2026-12-03 10:15:30 INFO message`.
- Errors and warnings are now written to standard error, so they stay visible on the screen when you redirect the normal output to a file.
- Update dependencies

## [0.1.1] - 2026-11-27

### Added

- CA certificate distribution page with install steps for each device.

### Changed

- The web screens use HTTPS.

## [0.1.0] - 2026-11-16

### Added

- Initial release.
