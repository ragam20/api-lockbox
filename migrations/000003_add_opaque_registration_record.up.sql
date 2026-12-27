ALTER TABLE users
    ADD COLUMN IF NOT EXISTS registration_record BYTEA,
    ALTER COLUMN auth_verifier DROP NOT NULL,
    ALTER COLUMN auth_verifier_salt DROP NOT NULL;
