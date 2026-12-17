-- Labels saved while Valhalla reported the state as "None" are looked up again.

-- +goose Up
UPDATE place_names
   SET label = NULL, looked_up_at = NULL, attempts = 0, next_attempt_at = now()
 WHERE label = 'None' OR label LIKE '%, None';

-- +goose Down
SELECT 1;
