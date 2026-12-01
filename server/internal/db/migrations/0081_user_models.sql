-- 用户模型来源独立持久化，种子升级不得覆盖或删除用户模型。
ALTER TABLE model_configs ADD COLUMN user_created INTEGER NOT NULL DEFAULT 0 CHECK (user_created IN (0, 1));
