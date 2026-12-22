export function toHex(v: number | undefined): string {
  return ("00" + v?.toString(16).toUpperCase()).substr(-2);
}

export function parseDataRate(rate: string | undefined): number {
    if (!rate) return 0;

    const match = rate.match(/^(\d+)\s*(Gbps|Mbps|Kbps|bps)$/i);
    if (!match) return -1;

    const [, value, unit] = match;
    const numValue = parseFloat(value);

    switch (unit.toLowerCase()) {
        case 'gbps':
            return numValue * 1000000;
        case 'mbps':
            return numValue * 1000;
        case 'kbps':
            return numValue;
        case 'bps':
            return numValue / 1000;
        default:
            return 0;
    }
}

// incrementId counts the digits at the end of an ID up by one and keeps leading zeros:
// "imsi-001010000000009" -> "imsi-001010000000010". An ID without digits stays as it is.
export function incrementId(id: string): string {
  return id.replace(/\d+$/, (digits) => (BigInt(digits) + BigInt(1)).toString().padStart(digits.length, "0"));
}
