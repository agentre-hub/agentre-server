import { create, toBinary } from "@bufbuild/protobuf";
import { StructSchema, ValueSchema } from "@bufbuild/protobuf/wkt";

function value(v: unknown) {
  if (typeof v === "string") {
    return create(ValueSchema, {
      kind: { case: "stringValue", value: v },
    });
  }
  if (typeof v === "number") {
    return create(ValueSchema, {
      kind: { case: "numberValue", value: v },
    });
  }
  if (typeof v === "boolean") {
    return create(ValueSchema, {
      kind: { case: "boolValue", value: v },
    });
  }
  throw new Error("unsupported test value");
}

/**
 * 用真的 protobuf 编码器造 -32009 的 details（`SyncVersions`）：
 * `google.protobuf.Struct` 里几个字段，值原样给。
 */
export function syncVersionsDetails(
  fields: Record<string, unknown>,
): Uint8Array {
  return toBinary(
    StructSchema,
    create(StructSchema, {
      fields: Object.fromEntries(
        Object.entries(fields).map(([key, v]) => [key, value(v)]),
      ),
    }),
  );
}
