# Sync

The sync connects the stores of many machines through a bucket. The bucket holds immutable sealed objects. A machine delivers its new rows as objects, and fetches the objects of other machines. A sync is the union of two sets of immutable rows.

This doc covers the rows of the [store](store.md). The sync of transcripts has its own part in [Transcripts](transcripts.md).

## Rules

1. A sync is idempotent. A second sync with no new object changes no row and writes no object.
2. Machines converge. Machines that deliver, fetch and compact at the same time end with the same rows.
3. A live object disappears only into a bundle. No row is in the bucket at one moment and in no object at the next.
4. A machine that holds every row can fill an empty bucket. A bucket can fill an empty machine.
5. A purged body does not stay. A machine that knows the purge never inserts the body or writes it into an object. It removes the body from each object that it meets.
6. The bucket cannot read or forge an object.
7. A write never waits for the bucket, and a read of local data never does.

## The bucket

A bucket is an S3 bucket, or a folder on a local disk. The sync sends five requests:

- put an object under a key, which replaces any object there;
- get an object;
- list the keys under a folder;
- delete an object;
- read the versioning state, only at `init` and `join`.

The sync sends no conditional write, and it creates no lock object.

- A key has two parts, a folder and a name, as `live/<name>`. Each part has 1 to 128 characters of `a-z`, `0-9`, `-` and `_`. So a key needs no escape, and no key is the folder of another.
- The folders are `keys/`, `live/` and `archive/` for rows. Transcripts use `session/` and `removed/`.
- A request is sent once. It follows no redirect and has no retry. A failed request is an error, and the next sync is the retry. Each request ends after ten minutes.
- memcore signs an S3 request with Signature Version 4, written with the standard library. It reads the keys of the bucket from `AWS_ACCESS_KEY_ID` and `AWS_SECRET_ACCESS_KEY`.
- The list must show an object after its put has returned. A store that shows it later only delays a fetch.
- A folder as a bucket uses the same requests. It needs an absolute path outside the store folder.

The file `bucket.json` in the store folder holds the address of the bucket. For an S3 bucket it also holds the secret key, so it has the mode `0600`.

### Versioning

A bucket that keeps old versions of its objects keeps a purged body after a delete. So `init` and `join` read the versioning state and refuse a bucket that keeps versions. A state of `Enabled` or `Suspended` counts as keeping them.

## The keys

- **The root key** is 32 random bytes. `init` creates it. It never goes to the bucket. It only wraps data keys.
- **A data key** is 32 random bytes with a random id of 16 bytes and a number. `init` creates the first one with the number 1. No person sees a data key.
- **A derived key** is HKDF-SHA-256 of the standard library. Its inputs are a parent key, a random salt of 32 bytes and a label. Its output has 32 bytes.
- **A sealed object** is a header and a sealed part. The header holds a magic text, a format version and the salt. A row object header also holds the id of its data key.
- **The seal** is AES-256-GCM with a nonce of 12 zero bytes. The whole header is the authenticated data. Each salt is new, so each derived key seals once. No count of objects wears a key out.
- **The labels** are `memcore key object 1` and `memcore row object 1`. A reader refuses a magic text or a format version that it does not know.
- **A key object** is a sealed object under the root key. Its sealed part holds the id, the number and the bytes of one data key. Its name is `keys/` and the SHA-256 of its bytes, in hex.

### Which data key seals

A sync lists `keys/` and opens each key object that its root key opens. It opens an object with the data key that the object header names. A new object is sealed with the data key of the highest number. A tie goes to the smaller id.

The text of the root key holds a floor: the lowest number of a data key that may seal. A machine also remembers the highest number that it ever saw. It never seals with a lower number than either one. When no such key is in the bucket, the delivery stops with an error. So a bucket that hides the newest key cannot make a machine seal with an older one.

A root key that opens no key object stops the sync with one error. The error names `memcore join`.

### The text of the root key

The root key is text of four parts: `memcore-key-1-<floor>-<key>-<check>`.

- `<floor>` is the floor in decimal, with no leading zero.
- `<key>` is the 32 bytes in base 64 for URLs without padding. It has 43 characters.
- `<check>` has 6 characters. They start the base 64 for URLs of the SHA-256 of the text, from its start through the key.

`join` refuses a text whose check does not fit, before it sends any request. So it finds a typing error early. memcore ships no word list.

The machine keeps the root key in the file `root.key` of the store folder, with the mode `0600`. A detached sync reads it there. memcore refuses a `root.key` that other users can read.

No command changes the root key.

## A row object

A row object holds rows of the synced tables.

- The plain bytes start with the line `memcore object 1`. One record follows for each row, in a fixed order: by table, then by key.
- A record starts with the line `<table> <count of fields>`. Each field has its name, one space, the byte length of its value and one line feed. The value and one more line feed follow.
- The tables, in order, are `content`, `purged`, `provenance`, `version` and `accept`.
- The bytes are compressed with zstd, and then sealed under a data key with the label of a row object.
- The key of the object is `live/` or `archive/` and the SHA-256 of its sealed bytes, in hex.
- A delivery cuts an object before the record that would pass 32 MiB of plain bytes. A reader refuses an object of more than 33 MiB of plain bytes, or of more than 64 MiB sealed.
- A body holds at most 32 MiB, so every body fits into one object. A write of the store refuses a larger body.

An object holds no field `version.id` and no field `content.hash`. Other fields still name versions and bodies, such as `parents`, `body`, `accept.version` and `purged.hash`. The receiver computes each id and hash from the fields, so no claimed key can differ from its content.

### What syncs

A table syncs when the primary key of a row names its content. So two machines never hold two different contents under one key.

- Synced: `version`, `content`, `purged`, `provenance` and `accept`.
- Not synced: `summary`, `parent`, `head`, `accepted`, and every other derived table. Each machine derives them again at an insert.
- Not synced: the state of the sync, the use log, `reflect.jsonl` and `answers.jsonl`.

A version id covers the content of a version, and not `reason`, `machine`, `session` and `time`. Two machines can write one version with different values there. An insert of a row that exists merges those fields by one rule. The row with the smaller tuple of time, machine id, session and reason wins, for all four fields together. An absent session or reason compares as the empty text.

An accept merges by the smaller tuple of time and machine. A purge row keeps the smaller time. Every machine applies these rules, so the rows converge.

## A delivery

1. A write marks its rows as undelivered, in a local table.
2. The delivery takes the undelivered rows, builds the sealed objects, and stores them in a local table of outgoing objects. In the same transaction, it clears the marks.
3. It puts each outgoing object under `live/`, oldest first. It removes an object from the local table after the put succeeded.

A crash after step 2 repeats step 3 with the same bytes, so with the same key. A write that comes later goes into the next object.

Sometimes the bucket holds no data key of a queued object, as after a refill. Then the delivery marks those rows again, and seals them with the chosen key.

### One rule for every writer

Four paths write row objects:

- a delivery;
- a compaction;
- the rewrite of an object by a fetch;
- the fill of an empty bucket by `init`.

Each uses one function to choose its rows. That function leaves out the body of every purged hash.

## A fetch

A fetch is a loop of passes. A machine keeps no cursor. Keys do not sort in the order of their arrival, so an object below a cursor would never be listed.

1. List `live/` and `archive/` to their end.
2. Get each key that the local table of ingested keys does not hold.
3. Check each object, in this order: the name, the seal, the size and the form of its rows.
4. Apply the pass in one transaction, in two stages. First insert every purge row, and remove the bodies that they name. Then insert the other rows, and refuse each body whose hash is purged.
5. Record each key as ingested, with the hashes of the bodies that its object held.

The checks mean these:

- The name is the SHA-256 of the downloaded bytes.
- The seal opens with a data key that the bucket holds.
- The size stays within the limits of a row object.
- Each row has the form that a write of the store produces.

An object that fails a check is refused as a whole. The fetch records no key for it, and it holds back no other object. The refusal has a class: `name`, `seal`, `size` or `rows`. `review` lists each refused object with its class.

A get that finds no object means that a compaction removed it after the list. Its rows are in a bundle, so the fetch goes on.

An object that holds a purged body is never recorded as ingested. The machine puts its other rows into new bundles, checks them with a list, and records them. Then it deletes the object. So an object that a late retry puts back is cleaned again.

A new purge row removes from the table of ingested keys each key whose object held that body. So the next pass gets those objects again, and the rewrite cleans them.

A fetch ends after a pass that finds nothing new. It also ends after 8 passes, and the next sync goes on. So a compaction during a fetch delays that fetch, and loses nothing.

## A compaction

A compaction writes the rows of many objects into few bundles, and deletes those objects. A bundle is a row object under `archive/`.

- **When.** A sync compacts after a fetch that ended. The compaction does nothing unless the bucket holds more than 64 live objects, or more than 8 small bundles.
- **A small bundle** holds under 16 MiB of plain bytes. The machine records that size when it ingests the bundle, because a list gives only the sealed size. A full bundle is never rewritten for its count.
- **What it reads.** With more than 64 live objects, it reads every live object that this machine ingested. With more than 8 small bundles, it reads every small bundle that this machine ingested. It also reads the small bundles when they number 8 and live objects are compacted. Otherwise the next compaction would write objects again.
- **How.** It checks each object as a fetch does. It writes the rows into bundles with the rule of every writer. It writes a body once. A body that alone fills 16 MiB gets a bundle of its own. So one compaction leaves at most one small bundle.
- **The order.** It puts the bundles, lists `archive/` to confirm them, and records them as ingested. Only then it deletes the objects that it read. A failed request stops it before any delete.
- **No lock.** Two machines can compact the same objects. Each writes its own bundles with the same rows, and the inserts ignore the second.

A compaction never deletes an object that it did not ingest. It never deletes a bundle that it just wrote, and it never drops a purge row.

## A purge in the bucket

`purge <path>@<version>` removes a body here and in the bucket. With a bucket, the command holds `sync.lock` through these steps:

1. It fetches.
2. It inserts the purge row and removes the body locally, with its summary. It also removes from the table of ingested keys each key whose object held the body.
3. It fetches again. The rewrite replaces each of those objects by bundles of their other rows.
4. It delivers the purge row.

A failed fetch stops neither the local purge nor its delivery. The command then says that the bucket may still hold the body, and the next sync goes on. A machine rewrites only the objects that held the body, and never the whole bucket.

Another machine removes the body at its next fetch. The purge row reaches it first, because the first stage of a pass inserts every purge row. Then the machine removes the body, and rewrites each object that still holds it.

A purge row stays in the bucket for good. No compaction and no rewrite drops it. So a machine that was offline for weeks still learns of the purge.

### What a purge promises

A machine can still put an object with the purged body later. It may have been offline, or paused in the middle of an upload. No machine prevents that without a lock. So the promise is rule 5: every machine that knows the purge refuses the body. It rewrites any object in which it meets the body, at once and without the thresholds of a compaction.

The purge also leaves copies outside the bucket, such as a transcript and a backup of the store folder.

## The order and the locks of a sync

`sync` is a hidden command. Each command of the store starts it in the background. It runs these parts in order:

1. The row work runs under `sync.lock`. It reads `bucket.json` and `root.key`. It fetches, and delivers, and compacts after a fetch that ended. Then it brings the folder `files` up to date. A store with no `bucket.json` skips all but the last step.
2. One archive pass runs under `archive.lock`.
3. The transcript work runs under `sync.lock` and `archive.lock`.
4. The sync drops the records of removed sessions from `reflect.jsonl`, and writes the time of its end into `sync.ended`.

The locks follow these rules:

- A process takes `sync.lock` first and `archive.lock` second. Each lock is tried once. A sync that finds `sync.lock` held at its start ends at once, and sends no request.
- A later lock held ends only its own phase. A held `archive.lock` ends the archive pass, and the transcript work then sends no request. The row requests of that run are done by then.
- `init`, `join` and `purge` take `sync.lock` too. A `purge` takes it only with a bucket. So no two of these jobs change the bucket at once.
- The transcript work runs only after a row sync that did not stop. See [Transcripts](transcripts.md).
- A failed request stops the row work of that run. The next sync is the retry.

A sync appends one line to `sync.log`. The line holds the counts of objects got, put and deleted, the passes, whether the fetch ended, and the bundles. It names each refused object with its class. It names the step and the class of a stop. The step is `keys`, `fetch`, `deliver` or `compact`. The class is `not found`, `no root key`, `hidden key`, `request` or `store`. The line holds no text of an error and no value of a field.

After a fetch that ended, the refused objects of the run replace the list that `review` prints.

### When a sync starts

A sync starts at the end of each command of the store, in a detached process. The command does not wait for it. `help`, `init`, `join`, `purge`, `serve` and `sync` start none, and neither does `hook tool`.

The start also needs one of these: the store holds `bucket.json`, or the machine holds transcripts. A sync does not start when another sync started or ended less than 30 seconds ago.

No timer and no service of the operating system exists. A machine that runs no command does not sync. A command that finds undelivered rows older than one hour says so in `orient` and `review`.

## `init` and `join`

### `init <bucket>`

`memcore init <bucket>` connects a new store to an empty bucket. Only the person runs it. The bucket is an absolute path of a folder, or `https://<endpoint>/<bucket>[/<prefix>]` with `--region <region>`. `--path-style` selects path-style addresses.

The command takes `sync.lock`. Then it does these steps:

1. It refuses a bucket that keeps versions, and a bucket that holds any object.
2. It seeds the voice skill in a store with no version.
3. It creates the root key with the floor 1, and a data key with the number 1.
4. It puts the key object, lists `keys/` again, and refuses a key object that its root key does not open. Another `init` made that object at the same moment. The person empties the bucket and runs `init` once.
5. It writes `root.key` and `bucket.json`.
6. It prints the root key once.
7. It marks every row of the store as undelivered, and delivers them.

So a machine that holds rows fills the bucket from its store. The next sync compacts those objects.

On a store that has a root key, `init <bucket>` fills an empty bucket again. It keeps the root key and prints no key. It creates a data key with the number after the highest that the store saw. This is the refill after a lost bucket.

`init` also sets up the machine. See [Install](install.md).

### `join <bucket>`

`memcore join <bucket>` connects a store to the bucket of another machine. Only the person runs it. It reads the text of the root key from standard input. It takes the same bucket arguments as `init`.

1. It refuses a root key whose check does not fit, before any request.
2. It takes `sync.lock`. It refuses a bucket that keeps versions. It also refuses a root key that opens no key object of the bucket.
3. It writes `root.key` and `bucket.json`.
4. It fetches until a fetch ends.
5. It brings the folder `files` up to date, and sets up Claude Code. It seeds no voice skill.

The rows that the store held before stay undelivered. The next sync delivers them.

## What the bucket learns

A person who controls the bucket cannot read an object, and cannot make a valid one. That person learns the count of the objects and the size of each. That person also learns the times of the requests, the address of each machine, and how many data keys exist.

That person can delete objects. A machine that holds every row fills the bucket again with `init`.

That person can also serve an old state. A machine that joins then gets valid and old rows, and it can get a body that was purged later. The sync does not detect this.
