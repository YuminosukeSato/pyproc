---
title: Changelog - pyproc
description: Release history and changes
keywords: changelog, releases, versions
---

# Changelog

All notable changes to pyproc will be documented here.

## Recent Releases

See [GitHub Releases](https://github.com/YuminosukeSato/pyproc/releases) for the full changelog.

---

## Version History

### v1.0.0 milestone

Evaluate the matched Go and Python 1.0.0 candidates with the [upgrade and rollback guide](../compatibility/upgrade.md). The milestone remains subject to the release criteria.

### v0.11.0 milestone

Follow the [recovery drill](../guides/recovery.md) to observe capacity loss, recreate a managed pool and verify every new worker. The example covers controlled failures on a local host.

### v0.10.0 milestone

Try the [inference pilot](../guides/inference.md) with synthetic tickets and product recommendations. The pilot measures correctness and latency under load. Dedicated host trials remain open.

### v0.9.0 milestone

Review the public Go API snapshot, cross-language contracts and corrected latency measurements. The reference worker remains 0.2.0. Check [GitHub Releases](https://github.com/YuminosukeSato/pyproc/releases) for tag availability.

### v0.8.0

Security release, together with pyproc-worker 0.2.0. Requires Go 1.26. See the
[changelog](https://github.com/YuminosukeSato/pyproc/blob/main/CHANGELOG.md) for the upgrade notes.

### [v0.3.0](https://github.com/YuminosukeSato/pyproc/releases/tag/v0.3.0)

**Added**:
- Type-safe API with `CallTyped[TIn, TOut]`
- Compile-time type checking with Go generics
- Enhanced documentation site

**Changed**:
- Improved error handling
- Better health check mechanism

### [v0.2.0](https://github.com/YuminosukeSato/pyproc/releases/tag/v0.2.0)

**Added**:
- Worker pool implementation
- Round-robin load balancing
- Worker health checks

### [v0.1.0](https://github.com/YuminosukeSato/pyproc/releases/tag/v0.1.0)

**Initial Release**:
- Basic IPC over Unix Domain Sockets
- Python worker with `@expose` decorator
- JSON protocol

---

## Upcoming

See the [vision and roadmap](../roadmap.md) for release goals and evaluation criteria.
