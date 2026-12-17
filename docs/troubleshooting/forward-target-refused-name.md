---
title: A Site Fails with "no such host" for a Forward Target Name
description: Understand the proxy log message for a forward target name that Charon refused, and how to fix it.
---

## A Site Fails with "no such host" for a Forward Target Name

### What You See

A site you set up shows an error, such as `502 Bad Gateway`. Your proxy log has a line like this:

```text
lookup <name> on 127.0.0.11:53: no such host
```

`<name>` is the name you typed as the forward target, such as `app.internal.example.com`.

Charon's own log may also show this warning. It does not always appear:

```text
Upstream name answer: addresses forward targets may not use were not returned
```

### What It Means

The name exists, but every address it points to is one that Charon does not allow a forward target to use. Charon keeps those addresses away from the proxy, so the proxy reports that the name cannot be found. The name is not broken. Charon has refused its addresses.

Charon writes this warning only a few times in a short period, so you may see it once and not again. The warning does not show the name, so use the steps below to check it.

A real DNS problem (the name is not set up anywhere) shows the same proxy line, but Charon's warning does not appear. If you do not see the warning, skip to **If no address is refused** below.

### How to Check

1. In Charon, open the site and write down its forward target name.
2. Open a terminal and run this, replacing the name with yours:

    ```bash
    nslookup app.internal.example.com
    ```

3. Write down each address in the answer.
4. Compare each address with the list in [Forward Targets](../features/orthrus.md#forward-targets). Charon refuses these addresses:
    - Link-local addresses: `169.254.x.x` or `fe80:...`. This includes the cloud metadata address `169.254.169.254`.
    - Multicast and broadcast addresses, and `0.0.0.0`.
    - This computer's own addresses (such as `127.0.0.1`) on a port that Charon uses itself, such as `2019` or `8085`.

If one of the addresses is on this list, follow **If an address is refused** below. If none of them are, follow **If no address is refused**.

### How to Fix

#### If an address is refused

1. Change the forward target to an address Charon allows. Most often this is the device's normal network address, such as `192.168.1.50`, together with the port your app uses. Private network addresses are allowed.
2. If you manage the name yourself (for example, a DNS record you created), change that record so it points to an allowed address. DNS changes can take a few hours to spread.
3. Save the site, then try it again.

#### If no address is refused

1. Check that the name is spelled correctly in Charon.
2. Check the name in the place where you manage your domain. Add or fix the record if it is missing or wrong.
3. Wait a few minutes, then try the site again.

### Still Stuck?

- Read the full list of rules in [Forward Targets](../features/orthrus.md#forward-targets).
- Ask for help on the [Charon issues page](https://github.com/StyxWorks/charon/issues).
