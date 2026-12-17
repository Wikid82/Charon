---
title: Performance and Sizing
description: How much disk space Charon's uptime history needs, what makes Charon slower, and how to keep the database small.
---

# Performance and Sizing

For a typical home setup you do not need to tune anything. The thing that grows over time is **uptime history**, so this page helps you plan disk space and keep Charon quick as you add monitors.

## What makes the biggest difference

| What | Effect | What you can do |
| --- | --- | --- |
| **Number of monitors** | Each one adds checks and history | Pause or delete monitors you do not need |
| **Check interval** | Checking twice as often creates twice the history | Use longer intervals for less important services |
| **Heartbeat retention** | Keeping more days takes more disk space | Keep only as many days as you look back on |
| **Slow disk** | Pages and checks wait for the database | Keep Charon's data on an SSD rather than an SD card or network drive |

## How much disk space uptime history needs

These figures are for monitors that check every **60 seconds** (the default). They are rounded estimates based on a measured database of 150 monitors with 7 days of history.

| Monitors | 7 days kept | 30 days kept (default) | 90 days kept |
| --- | --- | --- | --- |
| 10 | about 40 MB | about 160 MB | about 480 MB |
| 25 | about 90 MB | about 400 MB | about 1.2 GB |
| 50 | about 190 MB | about 800 MB | about 2.4 GB |
| 150 | about 560 MB | about 2.4 GB | about 7.2 GB |

- Checking every **30 seconds** doubles these numbers.
- Checking every **5 minutes** cuts them to about one fifth.
- Leave extra room. Optimizing the database needs free disk space of roughly **twice your actual data** while it works, and your backups need space too.

## How fast it is

In a test with **150 proxy hosts**, **150 monitors** and **7 days** of history on a development computer:

- Listing the proxy hosts took less than a hundredth of a second.
- Refreshing the uptime overview took about a tenth of a second.

Your results depend on your processor and disk, so treat these as a guide.

> **Not measured yet:** Charon has no published test results for a Raspberry Pi or a small cloud server, or for how long it takes to apply changes with many proxy hosts. Those are tracked in [#1446](https://github.com/StyxWorks/charon/issues/1446) and [#1444](https://github.com/StyxWorks/charon/issues/1444).

## Settings that control the load

You set the check interval on each monitor. **Heartbeat retention**, **Default check interval** and **Worker pool size** are under **System Settings → Uptime Monitoring**. See [Uptime Monitoring](../features/uptime-monitoring.md#uptime-monitoring-engine-settings) for what each one does and when it takes effect.

## Shrinking a large database

1. **Lower Heartbeat retention.** Older history is removed within about an hour, and removed history cannot be brought back without a backup.
2. **Lengthen check intervals** so less new history is created.
3. **Let Charon give the space back.** It does this by itself in the background. On an older database it may need one restart.
4. **Check the Database page** under **Tasks → Database**. It shows the size and free disk space. If you would rather not wait, press **Reclaim space on next restart**, then restart Charon.

Make a [backup](../features/backup-restore.md) before large changes. For more detail, see [Database Maintenance](../database-maintenance.md).
