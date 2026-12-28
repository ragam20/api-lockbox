DO $$
BEGIN
    LOCK TABLE users IN ACCESS EXCLUSIVE MODE;

    IF EXISTS (SELECT 1 FROM users WHERE registration_record IS NOT NULL) THEN
        RAISE EXCEPTION 'Cannot drop registration_record while OPAQUE credentials exist';
    END IF;

    ALTER TABLE users
        ALTER COLUMN auth_verifier SET NOT NULL,
        ALTER COLUMN auth_verifier_salt SET NOT NULL,
        DROP COLUMN registration_record;
END;
$$;
