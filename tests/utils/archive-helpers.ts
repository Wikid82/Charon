import { promises as fs } from 'fs';
import * as tar from 'tar';
import type { ReadEntry } from 'tar';
import * as path from 'path';
import { createWriteStream } from 'fs';
import { randomBytes } from 'crypto';
import { gzipSync } from 'zlib';

export interface ArchiveOptions {
  format: 'tar.gz' | 'zip';
  compression?: 'high' | 'normal' | 'none';
  files: Record<string, string>; // filename -> content
}

/**
 * Create a tar.gz archive with specified files
 * @param files - Object mapping filenames to their content
 * @param outputPath - Absolute path where the archive should be created
 * @returns Absolute path to the created archive
 */
export async function createTarGz(
  files: Record<string, string>,
  outputPath: string
): Promise<string> {
  // Ensure parent directory exists
  await fs.mkdir(path.dirname(outputPath), { recursive: true });

  // Create temporary directory for files
  const tempDir = path.join(path.dirname(outputPath), `.temp-${Date.now()}`);
  await fs.mkdir(tempDir, { recursive: true });

  try {
    // Write all files to temp directory
    for (const [filename, content] of Object.entries(files)) {
      const filePath = path.join(tempDir, filename);
      await fs.mkdir(path.dirname(filePath), { recursive: true });
      await fs.writeFile(filePath, content, 'utf-8');
    }

    // Create tar.gz archive
    await tar.create(
      {
        gzip: true,
        file: outputPath,
        cwd: tempDir,
      },
      Object.keys(files)
    );

    return outputPath;
  } finally {
    // Clean up temp directory
    await fs.rm(tempDir, { recursive: true, force: true });
  }
}

/**
 * Approximate compressed size of zero bytes at gzip level 9. DEFLATE's best case is about 1032:1; 1000:1 is used as a
 * conservative floor so the payload is not sized below the requested ratio.
 */
const ZERO_BYTES_MAX_RATIO = 1000;

/**
 * Create a tar.gz whose uncompressed payload is 10MB and whose compression ratio is about `compressionRatio`.
 *
 * Zeros alone compress to roughly 1000:1, so the payload mixes in incompressible random bytes until the compressed
 * size is `uncompressed / compressionRatio`. The uncompressed size stays fixed, so callers still exceed a
 * decompressed-size limit whatever ratio they request.
 * @param outputPath - Absolute path where the archive should be created
 * @param compressionRatio - Target ratio of uncompressed to compressed size (default: 150). Must be at least 1.
 * @returns Absolute path to the created archive
 */
export async function createZipBomb(
  outputPath: string,
  compressionRatio: number = 150
): Promise<string> {
  if (!(compressionRatio >= 1)) {
    throw new Error(`compressionRatio must be at least 1, received ${compressionRatio}`);
  }

  // Ensure parent directory exists
  await fs.mkdir(path.dirname(outputPath), { recursive: true });

  // Create temporary directory
  const tempDir = path.join(path.dirname(outputPath), `.temp-zipbomb-${Date.now()}`);
  await fs.mkdir(tempDir, { recursive: true });

  try {
    const uncompressedSize = 10 * 1024 * 1024; // 10MB
    const targetCompressedSize = uncompressedSize / compressionRatio;
    const zeroFloorSize = uncompressedSize / ZERO_BYTES_MAX_RATIO;
    // Random bytes are incompressible, so they set the compressed size; the rest of the payload stays zeros.
    const randomSize = Math.min(uncompressedSize, Math.max(0, Math.round(targetCompressedSize - zeroFloorSize)));
    const compressibleData = Buffer.alloc(uncompressedSize - randomSize, 0);
    const incompressibleData = randomBytes(randomSize);

    const tempFilePath = path.join(tempDir, 'config.yaml');

    // Add valid YAML header to make it look legitimate
    const yamlHeader = Buffer.from(`api:
  server:
    listen_uri: 0.0.0.0:8080
# Padding data below to create compression ratio anomaly
# `, 'utf-8');

    await fs.writeFile(tempFilePath, Buffer.concat([yamlHeader, incompressibleData, compressibleData]));

    // Create tar.gz archive with maximum compression
    await tar.create(
      {
        gzip: {
          level: 9, // Maximum compression
        },
        file: outputPath,
        cwd: tempDir,
      },
      ['config.yaml']
    );

    return outputPath;
  } finally {
    // Clean up temp directory
    await fs.rm(tempDir, { recursive: true, force: true });
  }
}

/**
 * Create a corrupted archive file for testing error handling
 * @param outputPath - Absolute path where the corrupted archive should be created
 * @returns Absolute path to the created corrupted archive
 */
export async function createCorruptedArchive(
  outputPath: string
): Promise<string> {
  // Ensure parent directory exists
  await fs.mkdir(path.dirname(outputPath), { recursive: true });

  // Create a file that starts with gzip magic bytes but has corrupted data
  const gzipMagicBytes = Buffer.from([0x1f, 0x8b]); // gzip signature
  const corruptedData = Buffer.from('this is not valid gzip data after the magic bytes');

  const corruptedArchive = Buffer.concat([gzipMagicBytes, corruptedData]);

  await fs.writeFile(outputPath, corruptedArchive);

  return outputPath;
}

/**
 * Create a ZIP file (unsupported format) for testing format validation
 * @param files - Object mapping filenames to their content
 * @param outputPath - Absolute path where the ZIP should be created
 * @returns Absolute path to the created ZIP file
 */
export async function createZip(
  files: Record<string, string>,
  outputPath: string
): Promise<string> {
  // Ensure parent directory exists
  await fs.mkdir(path.dirname(outputPath), { recursive: true });

  // Create a minimal ZIP file with magic bytes
  // PK\x03\x04 is ZIP magic number
  const zipMagicBytes = Buffer.from([0x50, 0x4b, 0x03, 0x04]);

  // For testing, just create a file with ZIP signature
  // Real ZIP creation would require jszip or archiver library
  await fs.writeFile(outputPath, zipMagicBytes);

  return outputPath;
}

/**
 * Create an oversized archive for testing size limits
 * @param outputPath - Absolute path where the archive should be created
 * @param sizeMB - Size in megabytes (default: 51MB to exceed 50MB limit)
 * @returns Absolute path to the created archive
 */
export async function createOversizedArchive(
  outputPath: string,
  sizeMB: number = 51
): Promise<string> {
  // Ensure parent directory exists
  await fs.mkdir(path.dirname(outputPath), { recursive: true });

  // Create temporary directory
  const tempDir = path.join(path.dirname(outputPath), `.temp-oversized-${Date.now()}`);
  await fs.mkdir(tempDir, { recursive: true });

  try {
    // Create a large file (use random data so it doesn't compress well)
    const sizeBytes = sizeMB * 1024 * 1024;
    const chunkSize = 1024 * 1024; // 1MB chunks
    const tempFilePath = path.join(tempDir, 'large-config.yaml');

    // Write in chunks to avoid memory issues
    const writeStream = createWriteStream(tempFilePath);

    for (let i = 0; i < Math.ceil(sizeBytes / chunkSize); i++) {
      const remainingBytes = Math.min(chunkSize, sizeBytes - (i * chunkSize));
      // Use random data to prevent compression
      writeStream.write(randomBytes(remainingBytes));
    }

    await new Promise((resolve) => writeStream.end(resolve));

    // Create tar.gz archive
    await tar.create(
      {
        gzip: true,
        file: outputPath,
        cwd: tempDir,
      },
      ['large-config.yaml']
    );

    return outputPath;
  } finally {
    // Clean up temp directory
    await fs.rm(tempDir, { recursive: true, force: true });
  }
}

/** One entry of a hand-built tar archive. The name is written to the header exactly as given. */
export interface RawTarEntry {
  name: string;
  content: string;
}

function tarHeader(name: string, size: number): Buffer {
  const header = Buffer.alloc(512);
  header.write(name, 0, 100, 'utf-8');
  header.write('0000644\0', 100, 'ascii'); // mode
  header.write('0000000\0', 108, 'ascii'); // uid
  header.write('0000000\0', 116, 'ascii'); // gid
  header.write(`${size.toString(8).padStart(11, '0')}\0`, 124, 'ascii'); // size
  header.write('00000000000\0', 136, 'ascii'); // mtime
  header.write('        ', 148, 'ascii'); // checksum placeholder (spaces)
  header.write('0', 156, 'ascii'); // regular file
  header.write('ustar\0', 257, 'ascii');
  header.write('00', 263, 'ascii');

  const checksum = header.reduce((sum, byte) => sum + byte, 0);
  header.write(`${checksum.toString(8).padStart(6, '0')}\0 `, 148, 'ascii');
  return header;
}

/**
 * Create a tar.gz whose entry names are written verbatim, in order. `tar.create()` can rewrite
 * names such as "../../etc/passwd", and that rewriting differs between node-tar versions, so
 * archives that must carry a literal traversal entry are built block by block here.
 * @returns Absolute path to the created archive
 */
export async function createRawTarGz(entries: RawTarEntry[], outputPath: string): Promise<string> {
  await fs.mkdir(path.dirname(outputPath), { recursive: true });

  const blocks: Buffer[] = [];
  for (const { name, content } of entries) {
    const data = Buffer.from(content, 'utf-8');
    blocks.push(tarHeader(name, data.length), data, Buffer.alloc((512 - (data.length % 512)) % 512));
  }
  blocks.push(Buffer.alloc(1024)); // end-of-archive marker

  await fs.writeFile(outputPath, gzipSync(Buffer.concat(blocks)));
  return outputPath;
}

/**
 * Visits each entry of a tar.gz archive held in memory, in archive order. The gzip layer is
 * detected from the bytes. Entry bodies are only read when `visit` asks for them.
 */
async function forEachTarGzEntry(
  archive: Buffer,
  visit: (entry: ReadEntry) => Promise<void> | void
): Promise<void> {
  for await (const entry of tar.entries(archive)) {
    await visit(entry);
  }
}

/** The entry name as listed: directory entries always carry a trailing slash. */
function listedName(entry: ReadEntry): string {
  return entry.type === 'Directory' && !entry.path.endsWith('/') ? `${entry.path}/` : entry.path;
}

/**
 * List the entry names of a tar.gz archive held in memory, in archive order.
 * Directory entries keep their trailing slash so callers can tell them apart.
 */
export async function listTarGzEntries(archive: Buffer): Promise<string[]> {
  const names: string[] = [];
  await forEachTarGzEntry(archive, (entry) => {
    names.push(listedName(entry));
  });
  return names;
}

/**
 * Reads the text content of one entry (matched by exact path) from a tar.gz buffer, or null when absent.
 * A leading byte order mark is kept, as the bytes are decoded without stripping it.
 */
export async function readTarGzEntry(archive: Buffer, entryName: string): Promise<string | null> {
  let content: string | null = null;
  await forEachTarGzEntry(archive, async (entry) => {
    if (entry.path !== entryName) {
      return;
    }
    content = new TextDecoder('utf-8', { ignoreBOM: true }).decode(await entry.bytes());
  });
  return content;
}

/** Name of the hub item manifest that a CrowdSec export carries at the archive root. */
export const HUB_MANIFEST_NAME = 'charon-hub-items.json';

export interface HubItemRef {
  type: string;
  name: string;
}

/** Serialises a hub item manifest. Pass `version` or raw `items` to build an unsupported or damaged one. */
export function hubManifest(items: unknown[], version: number = 1): string {
  return JSON.stringify({ version, items });
}

/** A minimal profiles.yaml whose single profile names the given notifications. */
export function profilesYaml(notifications: string[]): string {
  const list = notifications.map((name) => `  - ${name}`).join('\n');
  return `name: default_ip_remediation
filters:
  - Alert.Remediation == true && Alert.GetScope() == "Ip"
decisions:
  - type: ban
    duration: 4h
notifications:
${list}
on_success: break
`;
}

/** A notification plugin config document with a placeholder URL. */
export function notificationYaml(...names: string[]): string {
  return names
    .map(
      (name) => `type: http
name: ${name}
log_level: info
format: ""
url: https://notify.example.invalid/hook
method: POST
`,
    )
    .join('---\n');
}

/** The text a CrowdSec export writes in place of a blanked notification value. */
export const BLANKED_VALUE = '<charon-redacted>';

export interface NotificationValues {
  /** Address the notification is sent to. */
  url?: string;
  /** Value of the Authorization header. */
  authorization?: string;
  /** Value of a second custom header. */
  apiToken?: string;
  /** Write the headers under a YAML anchor that nothing refers to (the export keeps no alias). */
  anchored?: boolean;
  /** Add comments to the document. */
  comments?: boolean;
}

/**
 * A notification plugin config document that carries values a CrowdSec export blanks
 * (the address, header values) next to values it keeps (type, name, log level, method).
 * Use obviously fake `SECRETTOKEN-` strings for the values.
 */
export function notificationYamlWithValues(name: string, values: NotificationValues = {}): string {
  const url = values.url ?? 'https://notify.example.invalid/hook/SECRETTOKEN-url';
  const authorization = values.authorization ?? 'Bearer SECRETTOKEN-auth';
  const apiToken = values.apiToken ?? 'SECRETTOKEN-header';
  const headers = values.anchored
    ? `headers: &shared
  Authorization: ${authorization}
  X-Api-Token: ${apiToken}
`
    : `headers:
  Authorization: ${authorization}
  X-Api-Token: ${apiToken}
`;
  const comments = values.comments ? '# SECRETTOKEN-comment\n' : '';
  return `${comments}type: http
name: ${name}
log_level: info
format: ""
url: ${url}
method: POST
${headers}`;
}

/**
 * A Slack notification file that reuses a kept value (the channel) through an anchor and an alias,
 * so an export of it still holds an alias.
 */
export function slackNotificationYamlWithAlias(name: string): string {
  return `type: slack
name: ${name}
webhook: https://hooks.example.invalid/SECRETTOKEN-url
channel: &c ops
username: *c
`;
}
