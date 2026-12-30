import {
  createMutableRegistry,
  type DescFile,
  type DescMessage,
  fromJson,
  type JsonValue,
  type MessageShape,
} from '@bufbuild/protobuf';
import { file_google_rpc_error_details } from '@gen/google/rpc/error_details_pb';

/**
 * The messages that may travel packed in an Any: the details of an error, and
 * what the pages that read operations add.
 */
const registry = createMutableRegistry(file_google_rpc_error_details);

/**
 * Makes known the messages of a file, such as an operation's metadata and
 * response, for decode to unpack.
 */
export function register(file: DescFile): void {
  for (const message of file.messages) {
    registry.add(message);
  }
}

/** A message the server sent, in a response or an event. */
export function decode<D extends DescMessage>(schema: D, json: JsonValue): MessageShape<D> {
  return fromJson(schema, json, { ignoreUnknownFields: true, registry });
}
