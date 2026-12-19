// Copyright 2015 Eryx <evorui at gmail dot com>, All rights reserved.
// Licensed under the Apache License, Version 2.0.

#include "template/render.h"

#include "util/fs.h"
#include "util/string_util.h"

namespace inagent {
    namespace template_ {

        // Linear-time ${key} scanner (avoids libstdc++ std::regex recursive
        // backtracking stack overflows and regex_error exceptions).
        std::string render_with_expand(
            const std::string& text,
            const std::map<std::string, std::string>& vars) {
            std::string result;
            result.reserve(text.size());

            size_t pos = 0;
            const size_t n = text.size();
            while (pos < n) {
                size_t start = text.find("${", pos);
                if (start == std::string::npos) {
                    result.append(text, pos, n - pos);
                    break;
                }
                result.append(text, pos, start - pos);
                size_t close = text.find('}', start + 2);
                if (close == std::string::npos) {
                    result.append(text, start, n - start);
                    break;
                }
                if (close == start + 2) {
                    // Empty ${} does not match ${[^}]+}
                    result.append("${}");
                    pos = close + 1;
                    continue;
                }
                std::string key = text.substr(start + 2, close - (start + 2));
                auto it = vars.find(key);
                if (it != vars.end()) {
                    result.append(it->second);
                } else {
                    result.append(text, start, close - start + 1);
                }
                pos = close + 1;
            }
            return result;
        }

        int file_render(const std::string& dst, const std::string& src,
                        const std::map<std::string, std::string>& vars,
                        mode_t perm) {
            std::string content = util::read_file(src);
            if (content.empty() && !util::file_exists(src)) {
                return -1;
            }

            std::string rendered = render_with_expand(content, vars);
            if (!util::write_file(dst, rendered, perm)) {
                return -1;
            }
            return 0;
        }

    } // namespace template_
} // namespace inagent
