// What the forms accept of a typed port and address.
export const isPort = (port: number) => Number.isInteger(port) && port >= 1 && port <= 65535;

// The four numbers of a dotted IPv4 address; undefined for anything else.
export function ipv4Octets(address: string): number[] | undefined {
  const match = /^(\d{1,3})\.(\d{1,3})\.(\d{1,3})\.(\d{1,3})$/.exec(address);
  const octets = match?.slice(1).map(Number);
  return octets?.every((octet) => octet <= 255) ? octets : undefined;
}
