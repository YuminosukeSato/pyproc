---
title: Getting Started Overview - pyproc
description: Your learning path for pyproc
keywords: getting started, tutorial, guide
---

# Getting Started

Welcome to pyproc! This guide will take you from zero to production-ready Python-Go integration.

## Learning Path

Follow these steps to master pyproc:

### 1. **Quick Start** (5 minutes)

Get pyproc running with a simple example.

[:octicons-arrow-right-24: Quick Start Tutorial](quick-start.md)

**You'll learn**:
- Install pyproc (Go + Python)
- Create a Python worker
- Call Python from Go
- Run your first example

---

### 2. **Installation** (10 minutes)

Detailed installation for different environments.

[:octicons-arrow-right-24: Installation Guide](installation.md)

**You'll learn**:
- Go module installation
- Python package setup
- Virtual environment configuration
- Development environment setup

---

### 3. **Your First Integration** (15 minutes)

Build a real integration step-by-step.

[:octicons-arrow-right-24: First Integration Guide](first-integration.md)

**You'll learn**:
- Design request/response types
- Implement Python ML model
- Configure worker pool
- Handle errors gracefully

---

## What's Next?

After completing Getting Started, explore these advanced topics:

<div class="grid cards" markdown>

-   :material-shield-check:{ .lg .middle } **Type-Safe API**

    ---

    Use Go generics for compile-time type checking

    [:octicons-arrow-right-24: Learn More](../guides/type-safe-api.md)

-   :material-speedometer:{ .lg .middle } **Performance Tuning**

    ---

    Optimize for low latency and high throughput

    [:octicons-arrow-right-24: Learn More](../guides/performance-tuning.md)

-   :material-rocket-launch:{ .lg .middle } **Deploy to Production**

    ---

    Docker, Kubernetes, and best practices

    [:octicons-arrow-right-24: Learn More](../deployment/docker.md)

-   :material-alert-circle:{ .lg .middle } **Troubleshooting**

    ---

    Fix common problems quickly

    [:octicons-arrow-right-24: Learn More](../deployment/troubleshooting.md)

</div>

---

## Prerequisites

Before you begin, ensure you have:

| Requirement | Version | Check Command |
|-------------|---------|---------------|
| **Go** | 1.26+ | `go version` |
| **Python** | 3.9–3.12 for 0.2.0, 3.9–3.15 for the [1.0.0 candidate](../compatibility/upgrade.md) | `python3 --version` |
| **Operating System** | Linux or macOS | Unix Domain Sockets required |

---

## Need Help?

- **Questions**: [GitHub Discussions](https://github.com/YuminosukeSato/pyproc/issues)
- **Bug Reports**: [GitHub Issues](https://github.com/YuminosukeSato/pyproc/issues)
- **Community**: [Contributing Guide](../community/contributing.md)
