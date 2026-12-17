---
title: Moving Charon to StyxWorks
description: What changed when Charon moved to the StyxWorks organization, and the one change you may need to make.
---

# Moving Charon to StyxWorks

Charon now lives under a new home called **StyxWorks**. Your Charon keeps working exactly as before. The only thing you might need to change is the name of the image you download.

---

## What Changed

| Where | Old address | New address |
| --- | --- | --- |
| Source code on GitHub | `github.com/Wikid82/Charon` | `github.com/StyxWorks/charon` |
| Docker image (GitHub copy) | `ghcr.io/wikid82/charon` | `ghcr.io/styxworks/charon` |
| Docker image (Docker Hub copy) | `wikid82/charon` | `styxworks/charon` |
| Documentation website | `wikid82.github.io/Charon/docs/` | `styxworks.github.io/charon/` |

The old names still work for now, but they will stop receiving updates on **March 31, 2027**.

---

## Do I Need to Do Anything?

**Yes, if** your setup file (usually called `docker-compose.yml`) contains the word `wikid82` in the image line.

**No, if** your image line already says `styxworks`, or you do not use Docker Compose.

---

## Step 1: Change the Image Name

1. Open your `docker-compose.yml` file in a text editor (Notepad on Windows, TextEdit on Mac, or any editor on Linux).
2. Find the line that starts with `image:` under Charon. It may look like this:

   ```yaml
   image: wikid82/charon:latest
   ```

3. Change `wikid82` to `styxworks`, so it reads:

   ```yaml
   image: styxworks/charon:latest
   ```

4. If you also run Orthrus (the optional remote agent), change its image line from `wikid82/orthrus` to `styxworks/orthrus` the same way.
5. Save the file.

---

## Step 2: Download the New Image and Restart

Open a terminal in the folder that contains your `docker-compose.yml` file, then run these two commands, one after the other:

```bash
docker compose pull
docker compose up -d
```

**Expected result:** The first command downloads the new image name. The second command restarts Charon. Open Charon in your browser as you normally do. Your sites and settings are kept.

---

## Step 3: Check It Worked

Run this command in the same folder:

```bash
docker compose images
```

**Expected result:** The list shows `styxworks/charon` for the Charon container.

---

## Frequently Asked Questions

**Will I lose my settings or sites?**
No. Changing the image name does not delete your data. Your Charon data is stored in the folder you set up earlier, and that stays the same.

**What happens if I do nothing?**
Your current Charon keeps running. After **March 31, 2027**, the old image name stops getting new versions, so you will miss updates and security fixes. Make the change before then.

**My image line says `ghcr.io/wikid82/charon`. What do I write?**
Write `ghcr.io/styxworks/charon`. Only the word `wikid82` changes to `styxworks`. Keep `ghcr.io/` and `charon` as they are.

**How do I check that a download is genuine?**
Newer images are signed with the StyxWorks name. Images from before the move were signed under the old name. The [Supply Chain Security User Guide](supply-chain-security-user-guide.md) shows how to check an image step by step.

**Where do I get help?**
Open an issue on the [Charon GitHub page](https://github.com/StyxWorks/charon/issues).
