# Inbox feed

Inbox is a regular feed with type `inbox`. Users read and delete its items
through the same routes as any other feed. `POST /api/v1/shares` is the only
Inbox-specific operation.

## Feed

Create the Inbox with `POST /api/v1/add` or `POST /api/v2/feeds` and
`"type":"inbox"`. The API ignores `title` and `url` for this type and always
stores the title `Inbox` and an empty URL. The existing `(user_id, url, type)`
uniqueness therefore allows one Inbox per user. Repeating the request returns
the same feed with `created: false`.

`GET /api/v1/feed_types` includes `inbox`. The parser and feed type detection do
not use it. `DELETE /api/v1/delete` and `DELETE /api/v2/feeds/{id}` return `409`
for an Inbox. The v2 body uses the `conflict` error code.

`GET /api/v1/get_items` and `GET /api/v2/items` accept `feed_id` to list one
feed. A missing or foreign feed returns an empty page.

## Sharing

```http
POST /api/v1/shares
Idempotency-Key: 6b0f0a52-2f0e-4a55-9d0c-0f3f4a1f7a11

{"item_id":20,"recipient_user_id":2,"note":"Worth reading"}
```

The API copies the sender's item into the recipient's Inbox. The copy is an
independent item, so later changes to the source do not affect it. The optional
note is limited to 500 characters. The response is:

```json
{"delivery_id":"...","sender_user_id":1,"note":"Worth reading","created_at":"...","recipient_user_id":2,"item_id":31,"feed_id":12}
```

| Status | Meaning |
| --- | --- |
| `201` | The item was delivered |
| `200` | A retry with the same key and payload; returns the first delivery |
| `400` | Missing key, key over 200 bytes, or malformed JSON |
| `403` | The recipient is the sender, or a cookie request failed the Origin check |
| `404` | The item is missing or foreign, or the recipient has no Inbox |
| `409` | The key was used for a different payload |
| `422` | Non-positive IDs or a note over 500 characters |

Keys belong to the sender. A retry never creates a second copy, even after the
sender deletes the source or the recipient deletes the copy.

Received items carry a `delivery` object with `delivery_id`, `sender_user_id`,
`created_at` and an optional `note`. It is present in the item list, both list
views, the single item, sync and changes responses. Other items omit the field.

## PostgreSQL prerequisite for infra

Infra owns all DDL. **No infra migration provides this contract yet.** Merge and
apply one before deploying this API version. It must be equivalent to:

```sql
CREATE TABLE public.inbox_deliveries (
    id UUID PRIMARY KEY,
    sender_user_id INTEGER NOT NULL REFERENCES public.users (id),
    feed_id INTEGER NOT NULL REFERENCES public.feed (id),
    -- No foreign key: the row must outlive a deleted item to answer retries.
    item_id INTEGER NOT NULL UNIQUE,
    note TEXT,
    idempotency_key TEXT NOT NULL,
    request_hash TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL,
    UNIQUE (sender_user_id, idempotency_key)
);
CREATE INDEX inbox_deliveries_feed_id_idx ON public.inbox_deliveries (feed_id);

GRANT SELECT, INSERT ON public.inbox_deliveries TO gkfeed_api;
GRANT SELECT ON public.inbox_deliveries TO gkfeed_backup;
GRANT INSERT ON public.item TO gkfeed_api;
GRANT USAGE ON SEQUENCE public.item_id_seq TO gkfeed_api;
```

Startup checks that the API role can read these columns and fails otherwise.
Once the migration has an ID, add it to the required IDs in `CheckSchema`.
