// What is put into an address keeps its slashes: the sign-in service refuses an address with %2F anywhere in it.
export const withSlashes = (encoded: string) => encoded.replaceAll("%2F", "/");
