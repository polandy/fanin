# Task view redesign: approved mockup

Placed by the [target of the whole web UI](../ui-target/concept.md) (approved 2026-12-22): the task page is reached from Work and the Inbox, its steps read Queued, Working, Checks, Merge, Done, the owner card is the Inbox item of the task, every confirmation is the one sheet, and there is no drawer. Where this text names another place, tab, menu or word, the target wins.

Approved by the owner on 2026-12-13. The files are kept as approved; later changes go to the
[UI spec](../../spec/ui.md) ("Task view"), not here.

- [`index.html`](index.html): the mockup, one self-contained file. The bar at the top switches the view (Phone 390 px,
  Desktop page, Desktop drawer), the state (Needs you, Running, In gate, Done, Failed) and, on the phone, the send
  button alternative.
- [`NOTES.md`](NOTES.md): information hierarchy, decisions with reasons, the API needs and the first cut of the
  implementation tasks.
- [`tasks.md`](tasks.md): the implementation tasks TV-1 to TV-18 as refined for queueing, in order.

The three open questions at the end of `NOTES.md` are settled by the approval: send button A (inside the card),
select then send on every device, and the confirm block for destructive options (Cancel) instead of the armed button.
The binding text is the "Task view" section of the UI spec, with the implementation tasks listed there.
