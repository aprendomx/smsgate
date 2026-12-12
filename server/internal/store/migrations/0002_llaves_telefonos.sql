-- Teléfonos a los que se limita una API key. Sin filas, la llave ve todos.
CREATE TABLE api_key_phones (
  api_key_id TEXT NOT NULL REFERENCES api_keys(id),
  phone_id TEXT NOT NULL REFERENCES phones(id),
  PRIMARY KEY (api_key_id, phone_id)
) WITHOUT ROWID;
