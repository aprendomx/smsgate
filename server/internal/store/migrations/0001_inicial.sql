-- Las fechas son milisegundos Unix en UTC.
CREATE TABLE phones (
  id TEXT PRIMARY KEY,
  name TEXT NOT NULL,
  number TEXT,
  token_hash BLOB NOT NULL UNIQUE,
  created_at INTEGER NOT NULL,
  revoked_at INTEGER,
  online INTEGER NOT NULL DEFAULT 0,
  last_seen INTEGER,
  app_version TEXT NOT NULL DEFAULT '',
  battery INTEGER,
  charging INTEGER NOT NULL DEFAULT 0,
  signal INTEGER,
  network TEXT NOT NULL DEFAULT '',
  sims TEXT NOT NULL DEFAULT '[]'
);

CREATE TABLE api_keys (
  id TEXT PRIMARY KEY,
  name TEXT NOT NULL,
  hash BLOB NOT NULL UNIQUE,
  perms TEXT NOT NULL,
  created_at INTEGER NOT NULL,
  last_used INTEGER,
  revoked_at INTEGER
);

CREATE TABLE messages (
  id TEXT PRIMARY KEY,
  api_key_id TEXT REFERENCES api_keys(id),
  request_id TEXT,
  request_hash BLOB,
  phone_id TEXT NOT NULL REFERENCES phones(id),
  sim INTEGER,
  to_number TEXT NOT NULL,
  content TEXT NOT NULL,
  parts INTEGER NOT NULL,
  status TEXT NOT NULL,
  error TEXT,
  attempts INTEGER NOT NULL DEFAULT 0,
  created_at INTEGER NOT NULL,
  expires_at INTEGER NOT NULL,
  dispatched_at INTEGER,
  acked_at INTEGER,
  sent_at INTEGER,
  delivered_at INTEGER,
  failed_at INTEGER,
  expired_at INTEGER,
  UNIQUE (api_key_id, request_id, to_number)
);
CREATE INDEX messages_created ON messages (created_at, id);
CREATE INDEX messages_number ON messages (to_number, created_at);
CREATE INDEX messages_phone_dispatch ON messages (phone_id, dispatched_at);
CREATE INDEX messages_open ON messages (status, phone_id, created_at)
  WHERE status IN ('queued', 'dispatched');

CREATE TABLE message_events (
  id INTEGER PRIMARY KEY,
  message_id TEXT NOT NULL REFERENCES messages(id),
  status TEXT NOT NULL,
  error TEXT,
  parts_sent INTEGER,
  parts_total INTEGER,
  applied INTEGER NOT NULL,
  at INTEGER NOT NULL,
  recorded_at INTEGER NOT NULL
);
CREATE INDEX message_events_message ON message_events (message_id, status);

CREATE TABLE inbound_messages (
  id TEXT PRIMARY KEY,
  phone_id TEXT NOT NULL REFERENCES phones(id),
  sim INTEGER,
  from_number TEXT NOT NULL,
  content TEXT NOT NULL,
  received_at INTEGER NOT NULL,
  created_at INTEGER NOT NULL,
  in_reply_to TEXT REFERENCES messages(id),
  opt_out INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX inbound_received ON inbound_messages (received_at, id);
CREATE INDEX inbound_number ON inbound_messages (from_number, received_at);

CREATE TABLE opt_outs (
  number TEXT PRIMARY KEY,
  inbound_id TEXT,
  created_at INTEGER NOT NULL
);

CREATE TABLE webhooks (
  id TEXT PRIMARY KEY,
  url TEXT NOT NULL,
  secret TEXT NOT NULL,
  events TEXT NOT NULL,
  no_content INTEGER NOT NULL DEFAULT 0,
  active INTEGER NOT NULL DEFAULT 1,
  created_at INTEGER NOT NULL
);

CREATE TABLE webhook_deliveries (
  id TEXT PRIMARY KEY,
  webhook_id TEXT NOT NULL REFERENCES webhooks(id) ON DELETE CASCADE,
  event_type TEXT NOT NULL,
  body BLOB NOT NULL,
  status TEXT NOT NULL DEFAULT 'pending',
  attempts INTEGER NOT NULL DEFAULT 0,
  next_attempt_at INTEGER NOT NULL,
  response_code INTEGER,
  last_error TEXT,
  created_at INTEGER NOT NULL,
  finished_at INTEGER
);
CREATE INDEX webhook_deliveries_due ON webhook_deliveries (next_attempt_at) WHERE status = 'pending';
CREATE INDEX webhook_deliveries_webhook ON webhook_deliveries (webhook_id);
CREATE INDEX webhook_deliveries_finished ON webhook_deliveries (finished_at);
