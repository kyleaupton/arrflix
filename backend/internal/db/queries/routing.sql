-- Routing rules

-- name: ListRoutingRules :many
select * from routing_rule
order by "position" asc;

-- name: GetRoutingRule :one
select * from routing_rule
where id = $1;

-- name: GetRoutingRuleForUpdate :one
select * from routing_rule
where id = $1
for update;

-- LockRoutingRules serializes writes that depend on the whole rule list
-- (create appends at the end, reorder permutes every rule) until the
-- surrounding transaction ends. Reads are not blocked.
-- name: LockRoutingRules :exec
lock table routing_rule in exclusive mode;

-- ListRoutingRulesReferencingForUpdate returns every rule whose downloader,
-- library or name template is the given one, locking each rule row. Unset
-- arguments match nothing.
-- name: ListRoutingRulesReferencingForUpdate :many
select * from routing_rule
where downloader_id = sqlc.narg(downloader_id)
   or library_id = sqlc.narg(library_id)
   or name_template_id = sqlc.narg(name_template_id)
order by "position"
for update;

-- name: CreateRoutingRule :one
insert into routing_rule (name, enabled, "position", conditions, downloader_id, library_id, name_template_id, save_to, "continue")
values (
  sqlc.arg(name),
  sqlc.arg(enabled),
  coalesce((select max("position") + 1 from routing_rule), 0),
  sqlc.arg(conditions),
  sqlc.arg(downloader_id),
  sqlc.arg(library_id),
  sqlc.arg(name_template_id),
  sqlc.narg(save_to),
  sqlc.arg(rule_continue)
)
returning *;

-- InsertRoutingRuleWithID recreates a rule under the id it had, for undo. It
-- goes last in the list; the caller puts it in its place.
-- name: InsertRoutingRuleWithID :one
insert into routing_rule (id, name, enabled, "position", conditions, downloader_id, library_id, name_template_id, save_to, "continue")
values (
  sqlc.arg(id),
  sqlc.arg(name),
  sqlc.arg(enabled),
  coalesce((select max("position") + 1 from routing_rule), 0),
  sqlc.arg(conditions),
  sqlc.arg(downloader_id),
  sqlc.arg(library_id),
  sqlc.arg(name_template_id),
  sqlc.narg(save_to),
  sqlc.arg(rule_continue)
)
returning *;

-- name: UpdateRoutingRule :one
update routing_rule
set name = sqlc.arg(name),
    enabled = sqlc.arg(enabled),
    conditions = sqlc.arg(conditions),
    downloader_id = sqlc.arg(downloader_id),
    library_id = sqlc.arg(library_id),
    name_template_id = sqlc.arg(name_template_id),
    save_to = sqlc.narg(save_to),
    "continue" = sqlc.arg(rule_continue),
    updated_at = now()
where id = sqlc.arg(id)
returning *;

-- name: DeleteRoutingRule :exec
delete from routing_rule where id = $1;

-- name: UpdateRoutingRulePositions :exec
update routing_rule as r
set "position" = u.pos,
    updated_at = now()
from (
  select unnest(sqlc.arg(ids)::uuid[]) as id,
         unnest(sqlc.arg(positions)::int[]) as pos
) as u
where r.id = u.id;
