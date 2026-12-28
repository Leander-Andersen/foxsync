## 111. What a request waits for

D1 answers in well under a millisecond, R2 and a new Worker instance do not: the time of a request is the number of
things it waits for one after another. `worker/test/workers/ops.test.ts` holds upper limits for them.

- A signed file (`signed` in `agent.ts`) is kept, when and only when its signature verified, in the instance's memory
  for 30 s. What is served or read from a release list comes from those very bytes. A failed check is not remembered,
  and nothing checked is stored anywhere that could be written to from outside. A changed or removed object is noticed
  within 30 s. The programs themselves are read from R2 every time.
- The list of versions reads R2 afresh and all versions at once; it is kept 30 s as before.
- The administrators' choices are one D1 batch; `ensureSchema` is one read when no migration is new.
- The overview reads the account's blobs for its growth only while its daily points do not say enough.
