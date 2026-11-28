---
title: "DRBD allow-two-primaries: только на время live migration"
date: 2026-11-25T23:40:00+01:00
slug: drbd-two-primaries
summary: "Почему dual-primary нельзя оставлять включённым и как это проверить."
tags: [storage, drbd]
doc_kind: review
aliases: [/articles/drbd-two-primaries/]
---

По сути, `allow-two-primaries` нужен ровно на время живой миграции виртуалки. Всё остальное время это приглашение к split-brain.

## Как проверить

```bash
drbdsetup show --show-defaults | grep allow-two-primaries
```

Если видите `yes` на ресурсе, который сейчас не мигрирует, — выключайте.
