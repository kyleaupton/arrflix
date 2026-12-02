-- A path mapping tells Arrflix where a downloader's folder appears on
-- Arrflix's side: a path the downloader reports under downloader_path is read
-- under arrflix_path instead. Mappings belong to one downloader and go with it.
DROP TABLE IF EXISTS volume_alias;
DROP TABLE IF EXISTS volume;

CREATE TABLE IF NOT EXISTS path_mapping (
  id UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
  downloader_id UUID NOT NULL REFERENCES downloader(id) ON DELETE CASCADE,
  downloader_path TEXT NOT NULL,
  arrflix_path TEXT NOT NULL,
  created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE UNIQUE INDEX IF NOT EXISTS uq_path_mapping_downloader_path
  ON path_mapping (downloader_id, downloader_path);
