ALTER TABLE astribot_iam_users DROP CONSTRAINT astribot_iam_users_role_check;
ALTER TABLE astribot_iam_users ADD CONSTRAINT astribot_iam_users_role_check
  CHECK (role IN ('admin', 'operator', 'viewer', 'robot-operator'));
