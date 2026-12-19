// Copyright 2015 Eryx <evorui at gmail dot com>, All rights reserved.
// Licensed under the Apache License, Version 2.0.

#include "util/fs.h"

#include <fcntl.h>
#include <sys/stat.h>
#include <unistd.h>

#include <cerrno>
#include <cstdio>
#include <cstring>
#include <fstream>
#include <sstream>
#include <string>

namespace inagent {
    namespace util {

        bool mkdir_all(const std::string& path, mode_t mode) {
            if (path.empty()) return false;
            size_t pos = 0;
            while ((pos = path.find('/', pos + 1)) != std::string::npos) {
                std::string sub = path.substr(0, pos);
                if (sub.empty()) continue;
                if (mkdir(sub.c_str(), mode) != 0 && errno != EEXIST) {
                    return false;
                }
            }
            if (mkdir(path.c_str(), mode) != 0 && errno != EEXIST) {
                return false;
            }
            return true;
        }

        std::string read_file(const std::string& path) {
            std::ifstream ifs(path, std::ios::in | std::ios::binary);
            if (!ifs.is_open()) return "";
            std::ostringstream ss;
            ss << ifs.rdbuf();
            return ss.str();
        }

        bool write_file(const std::string& path, const std::string& content,
                        mode_t mode) {
            std::string tmp = path + ".tmp." + std::to_string(getpid());
            int fd = open(tmp.c_str(), O_WRONLY | O_CREAT | O_TRUNC, mode);
            if (fd < 0) return false;

            size_t off = 0;
            while (off < content.size()) {
                ssize_t n =
                    ::write(fd, content.data() + off, content.size() - off);
                if (n < 0) {
                    if (errno == EINTR) continue;
                    close(fd);
                    unlink(tmp.c_str());
                    return false;
                }
                if (n == 0) {
                    close(fd);
                    unlink(tmp.c_str());
                    return false;
                }
                off += static_cast<size_t>(n);
            }
            if (fchmod(fd, mode) != 0 || fsync(fd) != 0 || close(fd) != 0) {
                unlink(tmp.c_str());
                return false;
            }
            if (std::rename(tmp.c_str(), path.c_str()) != 0) {
                unlink(tmp.c_str());
                return false;
            }
            return true;
        }

        bool file_exists(const std::string& path) {
            struct stat st;
            return stat(path.c_str(), &st) == 0;
        }

        int64_t file_mtime_ms(const std::string& path) {
            struct stat st;
            if (stat(path.c_str(), &st) != 0) return 0;
#ifdef __APPLE__
            return static_cast<int64_t>(st.st_mtimespec.tv_sec) * 1000 +
                   st.st_mtimespec.tv_nsec / 1000000;
#else
            return static_cast<int64_t>(st.st_mtim.tv_sec) * 1000 +
                   st.st_mtim.tv_nsec / 1000000;
#endif
        }

    } // namespace util
} // namespace inagent
