-- name: ListPathMappings :many
select * from path_mapping
order by downloader_id, downloader_path;

-- name: ListPathMappingsForDownloader :many
select * from path_mapping
where downloader_id = $1
order by downloader_path;

-- name: CreatePathMapping :exec
insert into path_mapping (downloader_id, downloader_path, arrflix_path)
values (sqlc.arg(downloader_id), sqlc.arg(downloader_path), sqlc.arg(arrflix_path));

-- name: DeletePathMappingsForDownloader :exec
delete from path_mapping where downloader_id = $1;
