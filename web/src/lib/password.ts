// The shortest password the server accepts (auth.MinPasswordLength in Go).
export const MIN_PASSWORD = 4
export const PASSWORD_HINT = `At least ${MIN_PASSWORD} characters.`
export const PASSWORD_TOO_SHORT = `Use at least ${MIN_PASSWORD} characters.`
