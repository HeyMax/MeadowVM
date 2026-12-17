import Foundation
import FoundationModels

// One invocation, one on-device session. No shell, tools, chat history or files.
func emit(_ status: String, _ result: Any? = nil) {
    var reply: [String: Any] = ["status": status]
    if let result { reply["result"] = result }
    if let data = try? JSONSerialization.data(withJSONObject: reply) {
        FileHandle.standardOutput.write(data)
    }
}

enum InputError: Error { case invalid }

@available(macOS 26.0, *)
func makeSchema(_ fields: [String: Any]) throws -> GenerationSchema {
    guard fields["type"] as? String == "object",
          let props = fields["properties"] as? [String: [String: Any]],
          let keys = fields["required"] as? [String],
          !keys.isEmpty, keys.count <= 64, keys.count == props.count,
          Set(keys) == Set(props.keys) else { throw InputError.invalid }
    var properties: [DynamicGenerationSchema.Property] = []
    for (i, key) in keys.enumerated() {
        guard let field = props[key] else { throw InputError.invalid }
        let value: DynamicGenerationSchema
        switch field["type"] as? String {
        case "string":
            if let choices = field["enum"] as? [String], !choices.isEmpty {
                value = DynamicGenerationSchema(name: "Choice\(i)", anyOf: choices)
            } else {
                value = DynamicGenerationSchema(type: String.self)
            }
        case "integer": value = DynamicGenerationSchema(type: Int.self)
        case "number": value = DynamicGenerationSchema(type: Double.self)
        case "boolean": value = DynamicGenerationSchema(type: Bool.self)
        default: throw InputError.invalid
        }
        properties.append(.init(name: key, description: field["description"] as? String, schema: value))
    }
    let root = DynamicGenerationSchema(name: "MeadowIntent", properties: properties)
    return try GenerationSchema(root: root, dependencies: [])
}

@available(macOS 26.0, *)
func run() async {
    let model = SystemLanguageModel.default
    switch model.availability {
    case .unavailable(.deviceNotEligible): emit("deviceNotEligible"); return
    case .unavailable(.appleIntelligenceNotEnabled): emit("disabled"); return
    case .unavailable(.modelNotReady): emit("notReady"); return
    case .available: break
    default: emit("unavailable"); return
    }
    if CommandLine.arguments.count == 2 && CommandLine.arguments[1] == "--status" {
        emit("available")
        return
    }
    do {
        let data = FileHandle.standardInput.readDataToEndOfFile()
        guard data.count <= 512 * 1024,
              let req = try JSONSerialization.jsonObject(with: data) as? [String: Any],
              let instructions = req["instructions"] as? String,
              let input = req["input"] as? String,
              let fields = req["schema"] as? [String: Any] else {throw InputError.invalid}
        let schema = try makeSchema(fields)
        let session = LanguageModelSession(model: model, tools: [], instructions: instructions)
        let response = try await session.respond(to: input, schema: schema,
            options: GenerationOptions(sampling: .greedy, maximumResponseTokens: 640))
        let json = Data(response.content.jsonString.utf8)
        guard let value = try JSONSerialization.jsonObject(with: json) as? [String: Any] else {
            throw InputError.invalid
        }
        emit("ok", value)
    } catch LanguageModelSession.GenerationError.exceededContextWindowSize(_) {
        emit("tooLong")
    } catch LanguageModelSession.GenerationError.unsupportedLanguageOrLocale(_) {
        emit("unsupportedLanguage")
    } catch LanguageModelSession.GenerationError.assetsUnavailable(_) {
        emit("notReady")
    } catch {
        emit("invalid")
    }
}

if #available(macOS 26.0, *) {
    await run()
} else {
    emit("unsupportedOS")
}
