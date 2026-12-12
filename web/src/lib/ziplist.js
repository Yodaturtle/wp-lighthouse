// Reads the names of the entries of a ZIP file from its central directory, without unpacking it.
// Only the end of the file and the directory itself are read, also for very large archives (ZIP64).

const EOCD = 0x06054b50;
const EOCD64 = 0x06064b50;
const LOCATOR64 = 0x07064b50;
const CENTRAL = 0x02014b50;

async function bytes(file, start, end) {
  return new DataView(await file.slice(start, end).arrayBuffer());
}

// zipDirectory returns { count, names } or null when the file is no ZIP archive. names stays empty
// when the archive holds more than maxNames entries: then only the count is known.
export async function zipDirectory(file, maxNames = 200) {
  const tail = Math.min(file.size, 65557);
  const end = await bytes(file, file.size - tail, file.size);
  let at = -1;
  for (let i = end.byteLength - 22; i >= 0; i--) {
    if (end.getUint32(i, true) === EOCD) {
      at = i;
      break;
    }
  }
  if (at < 0) return null;
  let count = end.getUint16(at + 10, true);
  let size = end.getUint32(at + 12, true);
  let offset = end.getUint32(at + 16, true);
  // ZIP64: the real values stand in the record the locator in front of the end record points to.
  if ((count === 0xffff || size === 0xffffffff || offset === 0xffffffff) && at >= 20 && end.getUint32(at - 20, true) === LOCATOR64) {
    const recordAt = Number(end.getBigUint64(at - 20 + 8, true));
    const record = await bytes(file, recordAt, recordAt + 56);
    if (record.getUint32(0, true) !== EOCD64) return null;
    count = Number(record.getBigUint64(32, true));
    size = Number(record.getBigUint64(40, true));
    offset = Number(record.getBigUint64(48, true));
  }
  if (count > maxNames) return { count, names: [] };
  const dir = await bytes(file, offset, offset + size);
  const names = [];
  const decoder = new TextDecoder();
  for (let p = 0; p + 46 <= dir.byteLength && names.length < count; ) {
    if (dir.getUint32(p, true) !== CENTRAL) return null;
    const nameLen = dir.getUint16(p + 28, true);
    const extraLen = dir.getUint16(p + 30, true);
    const commentLen = dir.getUint16(p + 32, true);
    names.push(decoder.decode(new Uint8Array(dir.buffer, dir.byteOffset + p + 46, nameLen)));
    p += 46 + nameLen + extraLen + commentLen;
  }
  return { count, names };
}

// backupPart tells what a chosen file is: the one-file backup ('all'), the database archive
// ('database'), the files archive ('files'), or '' when it is no ZIP archive.
export async function backupPart(file) {
  const dir = await zipDirectory(file).catch(() => null);
  if (!dir) return '';
  const base = (n) => n.split('/').pop().toLowerCase();
  const names = dir.names.map(base);
  if (names.some((n) => n === 'database.zip' || n === 'datenbank.zip') && names.some((n) => n === 'files.zip' || n === 'dateien.zip')) return 'all';
  // The dump lies at the top of the database archive; a .sql file deeper down belongs to the files.
  if (dir.names.some((n) => !n.includes('/') && n.toLowerCase().endsWith('.sql'))) return 'database';
  return 'files';
}
